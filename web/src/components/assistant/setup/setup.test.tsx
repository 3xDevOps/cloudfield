import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AppShell } from '@/components/shell/app-shell'
import type * as apiModule from '@/lib/api'
import { api } from '@/lib/api'
import type * as setupModule from '@/lib/assistant-setup'
import { setupApi, type SetupForm } from '@/lib/assistant-setup'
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
    ...over,
  }
}

const record = { version: 1, form_version: 1, path: 'new' as const, outcome: 'shown' as const, level: 'carry', chips: [], offers: 1, via: 'dashboard', shown_at: '2026-12-15T10:00:00Z', changed_at: '2026-12-15T10:00:00Z' }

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

  it('disable a capped option with its reason and name the admins who can change it', async () => {
    const cap = { disabled: true, reason: 'Your team allows up to Answer the routine in web (set by Mara, 1 Dec 2026).', workspaces: ['web'],
      admins: ['Mara'], request: 'Please let Assistants work at Carry it end to end in web (workspace settings → Assistants).' }
    vi.mocked(setupApi.get).mockResolvedValue(form({
      prefill: { level: 'answer_routine', chips: [] },
      questions: [{ ...form().questions[0], options: levelOptions.map((o) => (o.id === 'carry' || o.id === 'keep_moving' ? { ...o, cap } : o)) }, form().questions[1]],
    }))
    const aside = await openPanel()
    const region = await within(aside).findByRole('region', { name: 'How I work' })
    expect((within(region).getByRole('radio', { name: /Carry it end to end/ }) as HTMLButtonElement).disabled).toBe(true)
    expect(within(region).getAllByText(cap.reason).length).toBe(2)
    await userEvent.click(within(region).getAllByRole('button', { name: 'Ask an admin' })[0])
    const sheet = await screen.findByRole('dialog', { name: 'Ask an admin' })
    expect(within(sheet).getByText(/Who can change this: Mara\./)).toBeDefined()
    expect(within(sheet).getByText(cap.request)).toBeDefined()
    expect(within(sheet).getByRole('button', { name: 'Copy request' })).toBeDefined()
  })

  it('show the answers saved on another device on a conflict', async () => {
    const aside = await openPanel()
    await waitFor(() => expect(outcomes()).toEqual(['shown']))
    vi.mocked(setupApi.save).mockResolvedValue({ state: 'conflict', record: { ...record, version: 2, outcome: 'answered', level: 'answer_routine', chips: ['migrations'] },
      form: form({ record: { ...record, version: 2, outcome: 'answered', level: 'answer_routine', chips: ['migrations'] }, prefill: { level: 'answer_routine', chips: ['migrations'] } }) })
    await userEvent.click(within(aside).getByRole('button', { name: 'Carry my work' }))
    expect(await within(aside).findByText(/Saved on your other device at .*: Answer the routine\. Ask me first about Database migrations\./)).toBeDefined()
  })

  it('show the server’s error when a save fails, with nothing changed', async () => {
    const aside = await openPanel()
    await waitFor(() => expect(outcomes()).toEqual(['shown']))
    vi.mocked(setupApi.save).mockRejectedValue(new Error('assistant.setup.save: your team allows at most Answer the routine in every workspace you work in'))
    await userEvent.click(within(aside).getByRole('button', { name: 'Carry my work' }))
    expect((await within(aside).findByRole('alert')).textContent).toBe('Not saved · your team allows at most Answer the routine in every workspace you work in. Nothing changed.')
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

describe('exampleLines', () => {
  it('describe only step 1 and follow the first chip', () => {
    expect(exampleLines({ level: 'carry', chips: [] }, [1])[2]).toBe('New checkout wording → comes to you.')
    expect(exampleLines({ level: 'carry', chips: ['public_api', 'ci'] }, [1])[2]).toBe('A session changes a public API → comes to you.')
    expect(exampleLines({ level: 'carry', chips: [] }, [])[0]).toBe('A session asks which flag name to use → comes to you, with my pick.')
    expect(primaryLabel('answer_routine')).toBe('Answer the routine for me')
  })
})
