import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AppShell } from '@/components/shell/app-shell'
import type * as apiModule from '@/lib/api'
import { api, ApiError } from '@/lib/api'
import type { AssistantStatus } from '@/lib/assistant-types'
import type { AttentionItem, AttentionQuestion, QuestionPicture } from '@/lib/types'
import { useAsks, useBusy, useExpired } from '@/components/focus/decision'
import { useBatches, useSentAnswers } from '@/components/focus/group'
import { answeredHere, refused, useAnswerRefusals } from '@/routes/needs-you/ask-card'
import { refreshAttention, useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { alice, bob, run, runRecords, serverInfo, workspace } from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'
import { atViewport } from '@/test/viewport'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

Element.prototype.scrollIntoView = vi.fn()

const picture = (option: string, viewport: 'desktop' | 'phone'): QuestionPicture => ({
  packet_id: `pkt-${option}`, artifact_id: `art-${option}-${viewport}`, viewport, caption: `${option} at ${viewport} size`, alt: `${option} chart, ${viewport}`, revision: '7bd31ae0', verified: true,
})
const chart: AttentionQuestion = {
  id: 'q-chart', version: 2, group: { id: 'insights', name: 'weekly insights' }, text: 'How should Insights show session activity?', source: 'ask',
  options: ['a', 'b', 'c'].map((id, index) => ({ id, label: ['Daily bars', 'Hourly map', 'Trend line'][index], pictures: [picture(id, 'desktop'), picture(id, 'phone')] })),
  pick: 'b', default: 'a', urgency: 'soon', state: 'open',
}
const week: AttentionQuestion = {
  id: 'q-week', version: 1, group: { id: 'insights', name: 'weekly insights' }, text: 'Which day starts the week?', source: 'ask',
  options: [{ id: 'mon', label: 'Monday' }, { id: 'sun', label: 'Sunday' }], urgency: 'blocking', state: 'open',
}
const ask = (q: AttentionQuestion): AttentionItem => ({
  kind: 'ask', run_id: 'run_a', workspace_id: workspace.id, title: 'session run_a', harness: 'claude', reason: 'Asks you', since: '2026-12-04T13:00:00Z', question: q,
})

const status = (over: Partial<AssistantStatus> = {}): AssistantStatus => ({
  state: 'idle', agent: 'claude', agents: [{ name: 'claude', display_name: 'Claude Code', ready: true }], confirmations: [], auto_approve: false, suggest_auto_approve: false, share_view: true, ...over,
})

let items: AttentionItem[] = []

beforeEach(() => {
  StubSocket.install()
  localStorage.clear()
  atViewport(1440)
  items = [ask(chart), ask(week)]
  useStore.setState({
    ...useStore.getInitialState(),
    assistantStatus: status(),
    info: serverInfo,
    members: { [alice.id]: alice },
    workspaces: { [workspace.id]: workspace },
    hydrated: true,
    route: { name: 'board', params: {} },
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    onboarded: true,
  }, true)
  vi.mocked(api.assistantStatus).mockResolvedValue(status())
  vi.mocked(api.attentionList).mockImplementation(async () => ({ items }))
  vi.mocked(api.devArtifactDownload).mockResolvedValue(new Blob(['png']))
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn((blob: Blob) => `blob:${blob.size}`), revokeObjectURL: vi.fn() }))
})

afterEach(async () => {
  cleanup()
  await Promise.resolve()
  useAttention.setState({ items: null, error: undefined })
  useAnswerRefusals.setState({}, true)
  useSentAnswers.setState({}, true)
  useBatches.setState({}, true)
  useAsks.setState({}, true)
  useBusy.setState({}, true)
  useExpired.setState({}, true)
  answeredHere.clear()
  vi.clearAllMocks()
  vi.unstubAllGlobals()
})

async function openDecisions() {
  render(<AppShell />)
  await userEvent.click(await screen.findByRole('button', { name: 'Assistant' }))
  const aside = await screen.findByRole('complementary', { name: 'Assistant' })
  return within(await within(aside).findByRole('region', { name: 'Decisions' }))
}

describe('Focus in the Assistant', () => {
  it('announces the decisions and opens the blocker first, without a model call', async () => {
    const view = await openDecisions()
    expect(view.getByText('2 decisions on weekly insights. 1 blocks work.')).toBeDefined()
    expect(view.getByRole('region', { name: `Review ${week.text}` })).toBeDefined()
    expect(api.assistantPrompt).not.toHaveBeenCalled()
  })

  it('confirms through the person\'s own answer path and returns to the group with its receipt', async () => {
    vi.mocked(api.questionAnswer).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openDecisions()
    fireEvent.click(view.getByRole('button', { name: 'Back to session run_a' }))
    fireEvent.click(view.getByRole('button', { name: `Review ${chart.text}` }))
    const decision = within(view.getByRole('region', { name: `Review ${chart.text}` }))
    items = [ask(week)]
    fireEvent.click(decision.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(api.questionAnswer).toHaveBeenCalledTimes(1))
    expect(vi.mocked(api.questionAnswer).mock.calls[0]).toEqual(['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: expect.any(String) }])
    expect(await view.findByText('Answer sent to the session')).toBeDefined()
    expect(await view.findByText('1 decision left. 1 blocks work.')).toBeDefined()
    expect(view.getByText('Confirmed B · Hourly map')).toBeDefined()
    expect(api.assistantPrompt).not.toHaveBeenCalled()
  })

  it('shares one attempt with Needs you: an answer whose fate is unknown keeps its key across both homes', async () => {
    vi.mocked(api.questionAnswer).mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openDecisions()
    fireEvent.click(view.getByRole('button', { name: 'Back to session run_a' }))
    fireEvent.click(view.getByRole('button', { name: `Review ${chart.text}` }))
    fireEvent.click(within(view.getByRole('region', { name: `Review ${chart.text}` })).getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByRole('button', { name: 'Retry' })).toBeDefined()
    act(() => useStore.getState().navigate('needs-you', { question: 'q-chart' }))
    const main = within(await screen.findByRole('main'))
    const page = within(await main.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(page.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(api.questionAnswer).toHaveBeenCalledTimes(2))
    const [first, second] = vi.mocked(api.questionAnswer).mock.calls
    expect(second).toEqual(['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: first[2]!.idempotency_key }])
  })

  it('says when every decision is answered and leads back to Needs you', async () => {
    vi.mocked(api.questionAnswer).mockResolvedValue({ state: 'answered', version: 2 })
    items = [ask(chart)]
    const view = await openDecisions()
    items = []
    fireEvent.click(within(view.getByRole('region', { name: `Review ${chart.text}` })).getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('All decisions answered.')).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: 'Back to Needs you' }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: {} })
  })

  it('keeps decisions answerable while the Assistant still needs setup', async () => {
    useStore.setState({ assistantStatus: status({ state: 'setup' }) })
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ state: 'setup' }))
    const view = await openDecisions()
    expect(view.getByRole('region', { name: `Review ${week.text}` })).toBeDefined()
  })

  it('shows nothing when no decision waits', async () => {
    items = []
    render(<AppShell />)
    await userEvent.click(await screen.findByRole('button', { name: 'Assistant' }))
    const aside = await screen.findByRole('complementary', { name: 'Assistant' })
    await waitFor(() => expect(api.attentionList).toHaveBeenCalled())
    expect(within(aside).queryByRole('region', { name: 'Decisions' })).toBeNull()
  })
})

describe('Focus in the Assistant, round 1', () => {
  const both = async () => {
    const view = await openDecisions()
    fireEvent.click(view.getByRole('button', { name: 'Back to session run_a' }))
    fireEvent.click(view.getByRole('button', { name: `Review ${chart.text}` }))
    act(() => useStore.getState().navigate('needs-you', { question: 'q-chart' }))
    const main = within(await screen.findByRole('main'))
    return {
      panel: within(view.getByRole('region', { name: `Review ${chart.text}` })),
      page: within(await main.findByRole('region', { name: `Review ${chart.text}` })),
    }
  }
  const onPhone = async () => {
    atViewport(390)
    render(<AppShell />)
    await userEvent.click(await screen.findByRole('button', { name: 'Assistant' }))
    return within(await screen.findByRole('dialog', { name: 'Assistant' }))
  }
  const elsewhere = new ApiError(200, 'question q-chart was already answered', -32003, { reason: 'already_answered', version: 2, state: 'answered' })

  it('sends one answer at a time per question across both homes', async () => {
    let land = (_: { state: 'answered'; version: number }) => {}
    vi.mocked(api.questionAnswer).mockReturnValueOnce(new Promise((resolve) => (land = resolve)))
    const { panel, page } = await both()
    fireEvent.click(page.getByRole('radio', { name: 'A, Daily bars' }))
    fireEvent.click(page.getByRole('button', { name: /Confirm A/ }))
    fireEvent.click(panel.getByRole('button', { name: 'Sending…' }))
    fireEvent.click(panel.getByRole('radio', { name: 'C, Trend line' }))
    fireEvent.click(panel.getByRole('button', { name: 'Sending…' }))
    items = [ask(week)]
    await act(async () => land({ state: 'answered', version: 2 }))
    expect((await screen.findAllByText('Confirmed A · Daily bars')).length).toBeGreaterThan(0)
    expect(vi.mocked(api.questionAnswer).mock.calls).toEqual([['q-chart', { option_id: 'a' }, { version: 2, idempotency_key: expect.any(String) }]])
  })

  it('offers Retry only in the home that shows what it resends', async () => {
    vi.mocked(api.questionAnswer).mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'answered', version: 2 })
    const { panel, page } = await both()
    fireEvent.click(page.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(page.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use C' } })
    fireEvent.click(page.getByRole('button', { name: 'Send answer' }))
    expect(await page.findByRole('button', { name: 'Retry' })).toBeDefined()
    expect(panel.getByText('connection reset')).toBeDefined()
    expect(panel.queryByRole('button', { name: 'Retry' })).toBeNull()
    fireEvent.click(page.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(api.questionAnswer).toHaveBeenCalledTimes(2))
    const [first, second] = vi.mocked(api.questionAnswer).mock.calls
    expect(first).toEqual(['q-chart', { text: 'Use C' }, { version: 2, idempotency_key: expect.any(String) }])
    expect(second).toEqual(['q-chart', { text: 'Use C' }, { version: 2, idempotency_key: first[2]!.idempotency_key }])
  })

  it('moves focus to and announces a failure only in the home that sent it', async () => {
    vi.mocked(api.questionAnswer).mockRejectedValueOnce(new Error('connection reset'))
    const { panel, page } = await both()
    fireEvent.click(page.getByRole('button', { name: /Confirm B/ }))
    expect(await page.findByRole('alert')).toBeDefined()
    expect(page.getByRole('alert').contains(document.activeElement)).toBe(true)
    expect(panel.getByText('connection reset')).toBeDefined()
    expect(panel.queryByRole('alert')).toBeNull()
  })

  it('gives each home its own words field', async () => {
    const { panel, page } = await both()
    fireEvent.click(page.getByRole('button', { name: 'Answer in words' }))
    fireEvent.click(panel.getByRole('button', { name: 'Answer in words' }))
    const field = panel.getByRole('textbox', { name: 'Answer to session run_a' })
    expect(panel.getByText('Answer in words', { selector: 'label' }).getAttribute('for')).toBe(field.id)
    expect(field.id).not.toBe(page.getByRole('textbox', { name: 'Answer to session run_a' }).id)
  })

  it('keeps a refusal for a decision that left the list until it is dismissed, and never one for a plain question', async () => {
    items = [ask(chart)]
    vi.mocked(api.questionAnswer).mockRejectedValueOnce(elsewhere)
    const view = await openDecisions()
    act(() => refused('q-plain', { title: 'session run_b', text: 'a plain refusal' }))
    items = []
    fireEvent.click(within(view.getByRole('region', { name: `Review ${chart.text}` })).getByRole('button', { name: /Confirm B/ }))
    const aside = within(await screen.findByRole('complementary', { name: 'Assistant' }))
    expect(await aside.findByText('Your answer to session run_a')).toBeDefined()
    expect(aside.getByText('This decision was answered elsewhere.')).toBeDefined()
    expect(aside.getByRole('button', { name: 'View answer' })).toBeDefined()
    expect(aside.queryByText('a plain refusal')).toBeNull()
    fireEvent.click(aside.getByRole('button', { name: 'Dismiss' }))
    expect(aside.queryByText('Your answer to session run_a')).toBeNull()
  })

  it('reads what waits when it opens and when a session changes hands, not only on question events', async () => {
    useStore.setState({ runs: runRecords(run({ id: 'run_a', controller_member_id: bob.id })) })
    useAttention.setState({ items: [] })
    items = [ask(chart)]
    render(<AppShell />)
    await userEvent.click(await screen.findByRole('button', { name: 'Assistant' }))
    const aside = within(await screen.findByRole('complementary', { name: 'Assistant' }))
    expect(await aside.findByRole('region', { name: `Review ${chart.text}` })).toBeDefined()
    items = [ask(chart), ask(week)]
    act(() => useStore.setState({ runs: runRecords(run({ id: 'run_a' })) }))
    expect(await aside.findByRole('region', { name: `Review ${week.text}` })).toBeDefined()
  })

  it('names the session, the workspace and who asked above an open decision', async () => {
    useStore.setState({ runs: runRecords(run({ id: 'run_a', member_id: bob.id })), members: { [alice.id]: alice, [bob.id]: bob } })
    const view = await openDecisions()
    expect(view.getByText(`session run_a · ${workspace.name} · Asked by Bob`)).toBeDefined()
  })

  it('counts only the current batch, and says so politely', async () => {
    items = [ask(chart)]
    vi.mocked(api.questionAnswer).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openDecisions()
    expect(view.getByText('1 decision on weekly insights.').getAttribute('role')).toBe('status')
    items = []
    fireEvent.click(within(view.getByRole('region', { name: `Review ${chart.text}` })).getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('All decisions answered.')).toBeDefined()
    items = [ask({ ...week, id: 'q-next' })]
    await act(() => refreshAttention())
    expect(await view.findByText('1 decision on weekly insights. 1 blocks work.')).toBeDefined()
    expect(view.queryByText(/left\./)).toBeNull()
  })

  it('lets decisions give way so setup and Send stay reachable', async () => {
    const view = await openDecisions()
    const region = screen.getByRole('region', { name: 'Decisions' })
    expect(region.className).toContain('shrink')
    expect(region.className).not.toContain('shrink-0')
    expect(view.getByText('2 decisions on weekly insights. 1 blocks work.')).toBeDefined()
  })

  it('shares one scrolling height with setup cards and setup', async () => {
    useStore.setState({ assistantStatus: status({ state: 'setup' }) })
    vi.mocked(api.assistantStatus).mockResolvedValue(status({ state: 'setup' }))
    await openDecisions()
    expect(screen.getByRole('region', { name: 'Decisions' }).parentElement!.className).toContain('overflow-y-auto')
  })

  it('closes the sheet on a phone when it sends the person to Needs you', async () => {
    items = [ask(chart)]
    vi.mocked(api.questionAnswer).mockResolvedValueOnce({ state: 'answered', version: 2 })
    const sheet = await onPhone()
    items = []
    fireEvent.click(within(await sheet.findByRole('region', { name: `Review ${chart.text}` })).getByRole('button', { name: /Confirm B/ }))
    fireEvent.click(await sheet.findByRole('button', { name: 'Back to Needs you' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Assistant' })).toBeNull())
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: {} })
  })

  it('closes the sheet on a phone when it sends the person to a past answer', async () => {
    items = [ask(chart)]
    vi.mocked(api.questionAnswer).mockRejectedValueOnce(elsewhere)
    const sheet = await onPhone()
    items = []
    fireEvent.click(within(await sheet.findByRole('region', { name: `Review ${chart.text}` })).getByRole('button', { name: /Confirm B/ }))
    expect(await sheet.findByText('Your answer to session run_a')).toBeDefined()
    fireEvent.click(sheet.getByRole('button', { name: 'View answer' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Assistant' })).toBeNull())
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { tab: 'history' } })
  })
})
