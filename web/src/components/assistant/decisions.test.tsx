import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AppShell } from '@/components/shell/app-shell'
import type * as apiModule from '@/lib/api'
import { api, ApiError } from '@/lib/api'
import type { AssistantStatus } from '@/lib/assistant-types'
import type { AttentionItem, AttentionQuestion, QuestionPicture } from '@/lib/types'
import { useAsks, useAttempts, useBusy, useExpired, useWordDrafts } from '@/components/focus/decision'
import { useBatches, useSentAnswers } from '@/components/focus/group'
import { answeredHere, noteHome, refused, useAnswerRefusals } from '@/routes/needs-you/ask-card'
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
  useWordDrafts.setState({}, true)
  useAttempts.setState({}, true)
  answeredHere.clear()
  vi.clearAllMocks()
  vi.unstubAllGlobals()
})

/** The list reads return once the next answer was sent; a read before it, as Confirm's own, still finds what the page shows. */
function afterAnswer(next: AttentionItem[]) {
  const sent = vi.mocked(api.questionAnswer).mock.calls.length
  vi.mocked(api.attentionList).mockImplementation(async () => {
    if (vi.mocked(api.questionAnswer).mock.calls.length > sent) {
      items = next
      vi.mocked(api.attentionList).mockImplementation(async () => ({ items }))
    }
    return { items }
  })
}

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
    afterAnswer([ask(week)])
    fireEvent.click(decision.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(api.questionAnswer).toHaveBeenCalledTimes(1))
    expect(vi.mocked(api.questionAnswer).mock.calls[0]).toEqual(['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: expect.any(String) }])
    expect(await view.findByText('Answer sent to the session')).toBeDefined()
    expect(await view.findByText('1 decision left. 1 blocks work.')).toBeDefined()
    expect(view.getByText('Confirmed B, Hourly map')).toBeDefined()
    expect(api.assistantPrompt).not.toHaveBeenCalled()
  })

  it('reads the list before Confirm as Needs you does, and does not send when the read changes the chosen option', async () => {
    vi.mocked(api.questionAnswer).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openDecisions()
    fireEvent.click(view.getByRole('button', { name: 'Back to session run_a' }))
    fireEvent.click(view.getByRole('button', { name: `Review ${chart.text}` }))
    const decision = within(view.getByRole('region', { name: `Review ${chart.text}` }))
    items = [ask({ ...chart, current_revision: '9c42f06aa' }), ask(week)]
    fireEvent.click(decision.getByRole('button', { name: /Confirm B/ }))
    expect(await decision.findByText('This decision changed. Review it again.')).toBeDefined()
    expect(decision.getByText('Pictures out of date')).toBeDefined()
    expect(api.questionAnswer).not.toHaveBeenCalled()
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
    afterAnswer([])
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

  it('mounts no part of the Assistant\'s decisions while the panel stays closed', async () => {
    useStore.setState({ route: { name: 'needs-you', params: {} } })
    render(<AppShell />)
    expect((await screen.findAllByText(week.text)).length).toBeGreaterThan(0)
    expect(screen.queryByRole('region', { name: 'Decisions', hidden: true })).toBeNull()
    expect(screen.queryByRole('complementary', { name: 'Assistant', hidden: true })).toBeNull()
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
    expect((await screen.findAllByText('Confirmed A, Daily bars')).length).toBeGreaterThan(0)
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
    act(() => refused('q-plain', { title: 'session run_b', text: 'a plain refusal', workspace: workspace.id }))
    afterAnswer([])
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

  it('names an open group as its Needs you card does, with the workspace and who asked, and leaves the session to the back row', async () => {
    useStore.setState({ runs: runRecords(run({ id: 'run_a', member_id: bob.id })), members: { [alice.id]: alice, [bob.id]: bob } })
    const view = await openDecisions()
    expect(view.getByText('weekly insights')).toBeDefined()
    expect(view.getByText(`${workspace.name} / Asked by Bob / 2 decisions`)).toBeDefined()
    expect(view.getByRole('button', { name: 'Back to session run_a' })).toBeDefined()
    expect(view.queryByText(/session run_a \//)).toBeNull()
    expect(view.getByText('2 decisions on weekly insights. 1 blocks work.').className).toBe('sr-only')
  })

  it('counts only the current batch, and says so politely', async () => {
    items = [ask(chart)]
    vi.mocked(api.questionAnswer).mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openDecisions()
    expect(view.getByText('1 decision on weekly insights.').getAttribute('role')).toBe('status')
    afterAnswer([])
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

  it('keeps a whole picture and its caption above the actions on a phone, and fades what scrolls under them', async () => {
    items = [ask(chart)]
    const sheet = await onPhone()
    const region = await sheet.findByRole('region', { name: 'Decisions' })
    expect(region.className).toContain('min-h-[min(34rem,60%)]')
    expect(region.className).toContain('[&_[data-actions]]:shadow-[0_-1rem_1rem_-0.5rem_var(--color-raised)]')
    expect(region.className).not.toContain('min-h-[min(6rem,20%)]')
  })

  it('closes the sheet on a phone when it sends the person to Needs you', async () => {
    items = [ask(chart)]
    vi.mocked(api.questionAnswer).mockResolvedValueOnce({ state: 'answered', version: 2 })
    const sheet = await onPhone()
    afterAnswer([])
    fireEvent.click(within(await sheet.findByRole('region', { name: `Review ${chart.text}` })).getByRole('button', { name: /Confirm B/ }))
    fireEvent.click(await sheet.findByRole('button', { name: 'Back to Needs you' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Assistant' })).toBeNull())
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: {} })
  })

  it('closes the sheet on a phone when it opens New session with a follow-up', async () => {
    items = [ask({ ...chart, ended: true })]
    const sheet = await onPhone()
    fireEvent.click(within(await sheet.findByRole('region', { name: `Review ${chart.text}` })).getByRole('button', { name: /Follow up: B/ }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Assistant' })).toBeNull())
    expect(useStore.getState().route.name).toBe('launch')
    expect(useStore.getState().paletteLaunchFollowUp).toEqual({ question: 'q-chart', workspace: workspace.id })
  })

  it('closes the sheet on a phone when it sends the person to a past answer', async () => {
    items = [ask(chart)]
    vi.mocked(api.questionAnswer).mockRejectedValueOnce(elsewhere)
    const sheet = await onPhone()
    afterAnswer([])
    fireEvent.click(within(await sheet.findByRole('region', { name: `Review ${chart.text}` })).getByRole('button', { name: /Confirm B/ }))
    expect(await sheet.findByText('Your answer to session run_a')).toBeDefined()
    fireEvent.click(sheet.getByRole('button', { name: 'View answer' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Assistant' })).toBeNull())
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { tab: 'history' } })
  })
})

describe('Focus in the Assistant, round 2', () => {
  const both = async () => {
    const view = await openDecisions()
    fireEvent.click(view.getByRole('button', { name: 'Back to session run_a' }))
    fireEvent.click(view.getByRole('button', { name: `Review ${chart.text}` }))
    act(() => useStore.getState().navigate('needs-you', { question: 'q-chart' }))
    const main = within(await screen.findByRole('main'))
    return {
      view,
      panel: () => within(view.getByRole('region', { name: `Review ${chart.text}` })),
      page: within(await main.findByRole('region', { name: `Review ${chart.text}` })),
    }
  }
  const elsewhere = new ApiError(200, 'question q-chart was already answered', -32003, { reason: 'already_answered', version: 2, state: 'answered' })
  const other = { ...workspace, id: 'ws-other', name: 'other' }
  const answerAlerts = () => screen.getAllByRole('alert').filter((alert) => /Your answer to|Could not send your answer/.test(alert.textContent ?? ''))

  it('drops a decision\'s receipts and errors when its workspace is no longer visible, and keeps the rest', async () => {
    vi.mocked(api.questionAnswer).mockResolvedValue({ state: 'answered', version: 2 })
    useStore.setState({ workspaces: { [workspace.id]: workspace, [other.id]: other } })
    const view = await openDecisions()
    fireEvent.click(view.getByRole('button', { name: 'Back to session run_a' }))
    fireEvent.click(view.getByRole('button', { name: `Review ${chart.text}` }))
    afterAnswer([ask(week)])
    fireEvent.click(within(view.getByRole('region', { name: `Review ${chart.text}` })).getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('Answer sent to the session')).toBeDefined()
    act(() => {
      refused('q-gone', { title: 'session run_b', text: 'refused here', workspace: workspace.id, decision: true })
      refused('q-kept', { title: 'session run_c', text: 'refused there', workspace: other.id, decision: true })
    })
    act(() => useStore.setState({ workspaces: { [other.id]: other } }))
    expect(Object.keys(useAnswerRefusals.getState())).toEqual(['q-kept'])
    expect(useSentAnswers.getState()).toEqual({})
    expect(screen.queryByText('Answer sent to the session')).toBeNull()
    expect(screen.queryByText('Your answer to session run_b')).toBeNull()
    expect(screen.getByText('Your answer to session run_c')).toBeDefined()
  })

  it('forgets every draft, attempt, key and mark kept about a decision when its workspace is no longer visible', async () => {
    vi.mocked(api.questionAnswer).mockReturnValueOnce(new Promise(() => {})).mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'answered', version: 2 })
    useStore.setState({ workspaces: { [workspace.id]: workspace, [other.id]: other } })
    const view = await openDecisions()
    const decision = () => within(view.getByRole('region', { name: `Review ${chart.text}` }))
    const week = within(view.getByRole('region', { name: 'Review Which day starts the week?' }))
    fireEvent.click(week.getByRole('radio', { name: 'A, Monday' }))
    fireEvent.click(week.getByRole('button', { name: /Confirm A/ }))
    fireEvent.click(view.getByRole('button', { name: 'Back to session run_a' }))
    fireEvent.click(view.getByRole('button', { name: `Review ${chart.text}` }))
    const words = () => {
      if (!decision().queryByRole('textbox', { name: 'Answer to session run_a' })) fireEvent.click(decision().getByRole('button', { name: 'Answer in words' }))
      fireEvent.change(decision().getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use C' } })
    }
    words()
    fireEvent.click(decision().getByRole('button', { name: 'Send answer' }))
    expect(await decision().findByRole('button', { name: 'Retry' })).toBeDefined()
    act(() => {
      useExpired.setState({ 'q-chart\n2\nb': true, 'q-else\n1\na': true })
      useAsks.setState({ 'q-chart\n2': { state: 'failed', error: 'not now' } })
      noteHome('q-else', other.id)
    })
    expect(Object.keys(useWordDrafts.getState())).toEqual(['q-chart'])
    expect(useAttempts.getState()['q-chart']).toEqual({ version: 2, op: { kind: 'words', text: 'Use C' }, key: expect.any(String), seq: expect.any(Number), uncertain: true })
    expect(useBusy.getState()).toEqual({ 'q-week': true })
    expect(Object.values(useBatches.getState()).flat().sort()).toEqual(['q-chart', 'q-week'])
    act(() => useStore.setState({ workspaces: { [other.id]: other } }))
    expect(useWordDrafts.getState()).toEqual({})
    expect(useAttempts.getState()).toEqual({})
    expect(useBusy.getState()).toEqual({})
    expect(useAsks.getState()).toEqual({})
    expect(useExpired.getState()).toEqual({ 'q-else\n1\na': true })
    expect(useBatches.getState()).toEqual({})
    expect(useAnswerRefusals.getState()).toEqual({})
    act(() => useStore.setState({ workspaces: { [workspace.id]: workspace, [other.id]: other } }))
    words()
    expect(decision().queryByRole('button', { name: 'Retry' })).toBeNull()
    fireEvent.click(decision().getByRole('button', { name: 'Send answer' }))
    await waitFor(() => expect(api.questionAnswer).toHaveBeenCalledTimes(3))
    const [, failed, again] = vi.mocked(api.questionAnswer).mock.calls
    expect(failed).toEqual(['q-chart', { text: 'Use C' }, { version: 2, idempotency_key: expect.any(String) }])
    expect(again).toEqual(['q-chart', { text: 'Use C' }, { version: 2, idempotency_key: expect.any(String) }])
    expect(again[2]!.idempotency_key).not.toBe(failed[2]!.idempotency_key)
  })

  it.each([
    ['success', (land: (v: { state: 'answered'; version: number }) => void, _: (e: unknown) => void) => land({ state: 'answered', version: 2 })],
    ['failure', (_: (v: { state: 'answered'; version: number }) => void, fail: (e: unknown) => void) => fail(elsewhere)],
  ])('adds nothing when an answer\'s %s returns after its workspace is no longer visible', async (_, settle) => {
    let land = (_: { state: 'answered'; version: number }) => {}
    let fail = (_: unknown) => {}
    vi.mocked(api.questionAnswer).mockReturnValueOnce(new Promise((resolve, reject) => {
      land = resolve
      fail = reject
    }))
    items = [ask(chart)]
    const view = await openDecisions()
    afterAnswer([])
    fireEvent.click(within(view.getByRole('region', { name: `Review ${chart.text}` })).getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(api.questionAnswer).toHaveBeenCalledTimes(1))
    act(() => useStore.setState({ workspaces: {} }))
    await act(async () => settle(land, fail))
    await act(() => refreshAttention())
    expect(useAttention.getState().items).toEqual([])
    expect(vi.mocked(api.questionAnswer).mock.calls).toEqual([['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: expect.any(String) }]])
    expect(useAnswerRefusals.getState()).toEqual({})
    expect(useSentAnswers.getState()).toEqual({})
    expect(answeredHere.has('q-chart')).toBe(false)
    expect(screen.queryByText(/Your answer to|Answer sent to the session/)).toBeNull()
  })

  it('names a failed dismissal and offers Retry dismissal only where Dismiss shows, not beside words being written', async () => {
    items = [ask({ ...chart, ended: true, to_parent: true }), ask(week)]
    vi.mocked(api.questionDismiss).mockRejectedValueOnce(new Error('connection reset')).mockResolvedValue({ state: 'dismissed' })
    const { panel, page } = await both()
    fireEvent.click(panel().getByRole('button', { name: 'Answer in words' }))
    fireEvent.click(page.getByRole('button', { name: 'Dismiss' }))
    expect(await page.findByRole('button', { name: 'Retry dismissal' })).toBeDefined()
    expect(page.getByText('Could not dismiss the question')).toBeDefined()
    expect(panel().getByText('Could not dismiss the question')).toBeDefined()
    expect(panel().queryByRole('button', { name: /Retry/ })).toBeNull()
    fireEvent.click(page.getByRole('button', { name: 'Retry dismissal' }))
    await waitFor(() => expect(api.questionDismiss).toHaveBeenCalledTimes(2))
    expect(vi.mocked(api.questionDismiss).mock.calls).toEqual([['q-chart'], ['q-chart']])
    expect(api.questionAnswer).not.toHaveBeenCalled()
  })

  it('keeps the key and offers Retry when the gateway says the server did not answer, and drops it on a real refusal', async () => {
    const timeout = new ApiError(200, 'server did not answer question.answer within 1m0s', -32004)
    const invalid = new ApiError(200, 'question.answer: option z is not offered', -32602)
    vi.mocked(api.questionAnswer).mockRejectedValueOnce(timeout).mockRejectedValueOnce(timeout).mockRejectedValueOnce(invalid).mockResolvedValue({ state: 'answered', version: 2 })
    items = [ask(chart)]
    const view = await openDecisions()
    const decision = () => within(view.getByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(decision().getByRole('button', { name: /Confirm B/ }))
    fireEvent.click(await decision().findByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(api.questionAnswer).toHaveBeenCalledTimes(2))
    fireEvent.click(await decision().findByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(api.questionAnswer).toHaveBeenCalledTimes(3))
    expect(await decision().findByText('question.answer: option z is not offered')).toBeDefined()
    expect(decision().queryByRole('button', { name: 'Retry' })).toBeNull()
    fireEvent.click(decision().getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(api.questionAnswer).toHaveBeenCalledTimes(4))
    const calls = vi.mocked(api.questionAnswer).mock.calls
    const first = calls[0][2]!.idempotency_key
    expect(calls.slice(0, 3)).toEqual([0, 1, 2].map(() => ['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: first }]))
    expect(calls[3]).toEqual(['q-chart', { option_id: 'b' }, { version: 2, idempotency_key: expect.any(String) }])
    expect(calls[3][2]!.idempotency_key).not.toBe(first)
  })

  it('keeps a decision\'s refusal when a new batch arrives without it', async () => {
    items = [ask(chart)]
    vi.mocked(api.questionAnswer).mockRejectedValueOnce(elsewhere)
    const view = await openDecisions()
    afterAnswer([])
    fireEvent.click(within(view.getByRole('region', { name: `Review ${chart.text}` })).getByRole('button', { name: /Confirm B/ }))
    const aside = within(await screen.findByRole('complementary', { name: 'Assistant' }))
    expect(await aside.findByText('Your answer to session run_a')).toBeDefined()
    items = [ask({ ...week, id: 'q-next' })]
    await act(() => refreshAttention())
    expect(await aside.findByRole('region', { name: `Review ${week.text}` })).toBeDefined()
    expect(aside.getByText('Your answer to session run_a')).toBeDefined()
    expect(aside.getByText('This decision was answered elsewhere.')).toBeDefined()
  })

  it('announces a failure only in the home that sent it, after that home remounts', async () => {
    vi.mocked(api.questionAnswer).mockRejectedValueOnce(new Error('connection reset'))
    const { view, panel, page } = await both()
    fireEvent.click(panel().getByRole('button', { name: /Confirm B/ }))
    expect(await panel().findByRole('alert')).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: 'Back to session run_a' }))
    fireEvent.click(view.getByRole('button', { name: `Review ${chart.text}` }))
    expect(panel().getByText('connection reset')).toBeDefined()
    expect(page.getByText('connection reset')).toBeDefined()
    expect(answerAlerts()).toEqual([panel().getByRole('alert')])
  })

  it('announces a departed decision\'s refusal only in the home that sent it', async () => {
    vi.mocked(api.questionAnswer).mockRejectedValueOnce(elsewhere)
    const { panel } = await both()
    afterAnswer([ask(week)])
    fireEvent.click(panel().getByRole('button', { name: /Confirm B/ }))
    const aside = within(await screen.findByRole('complementary', { name: 'Assistant' }))
    expect(await aside.findByText('Your answer to session run_a')).toBeDefined()
    const main = within(screen.getByRole('main'))
    expect(await main.findByText('Your answer to session run_a')).toBeDefined()
    expect(answerAlerts()).toEqual([aside.getByRole('alert')])
  })

  it('holds a refusal with nothing else waiting in the same bounded, scrolling region', async () => {
    items = [ask(chart)]
    vi.mocked(api.questionAnswer).mockRejectedValueOnce(elsewhere)
    const view = await openDecisions()
    afterAnswer([])
    fireEvent.click(within(view.getByRole('region', { name: `Review ${chart.text}` })).getByRole('button', { name: /Confirm B/ }))
    const region = await screen.findByRole('region', { name: 'Decisions' })
    expect(await within(region).findByText('Your answer to session run_a')).toBeDefined()
    expect(within(region).queryByRole('region', { name: `Review ${chart.text}` })).toBeNull()
    expect(region.className).toContain('max-h-[70%]')
    expect(region.className).toContain('overflow-y-auto')
    expect(region.className).not.toContain('shrink-0')
  })
})

describe('Focus actions stay in reach in the Assistant', () => {
  const rowHeight = () => {
    const height = vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockImplementation(function (this: HTMLElement) {
      return this.hasAttribute('data-actions') ? 132 : 0
    })
    onTestFinished(() => height.mockRestore())
  }

  it.each(['desktop', 'phone'])('pins the actions on %s and keeps what scrolls into view above them', async (size) => {
    items = [ask(chart)]
    rowHeight()
    if (size === 'phone') atViewport(390)
    render(<AppShell />)
    await userEvent.click(await screen.findByRole('button', { name: 'Assistant' }))
    const region = await screen.findByRole('region', { name: 'Decisions' })
    const row = (await within(region).findByRole('region', { name: `Review ${chart.text}` })).querySelector('[data-actions]')!
    expect(row.closest('[data-pinned-actions]')).toBe(region)
    expect(region.className).toContain('[&_[data-actions]]:sticky')
    expect(region.className).toContain('scroll-pb-[calc(var(--actions-height,6rem)+0.75rem)]')
    expect(region.style.getPropertyValue('--actions-height')).toBe('132px')
  })

  it('pads for the tallest open decision\'s actions and clears the padding once none is open', async () => {
    items = [ask(chart), ask({ ...week, group: { id: 'calendar', name: 'calendar' } })]
    const height = vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockImplementation(function (this: HTMLElement) {
      if (!this.hasAttribute('data-actions')) return 0
      return this.closest(`[aria-label="Review ${chart.text}"]`) ? 140 : 100
    })
    onTestFinished(() => height.mockRestore())
    render(<AppShell />)
    await userEvent.click(await screen.findByRole('button', { name: 'Assistant' }))
    const region = await screen.findByRole('region', { name: 'Decisions' })
    const chartView = await within(region).findByRole('region', { name: `Review ${chart.text}` })
    const weekView = await within(region).findByRole('region', { name: `Review ${week.text}` })
    expect(region.style.getPropertyValue('--actions-height')).toBe('140px')
    await userEvent.click(within(chartView).getByRole('button', { name: /^Back to/ }))
    await waitFor(() => expect(region.style.getPropertyValue('--actions-height')).toBe('100px'))
    await userEvent.click(within(weekView).getByRole('button', { name: /^Back to/ }))
    await waitFor(() => expect(region.style.getPropertyValue('--actions-height')).toBe(''))
    // The scroll padding applies only while the region holds actions, so a folded panel reserves no room for them.
    const classes = region.className.split(' ')
    expect(classes).toContain('has-[[data-actions]]:scroll-pb-[calc(var(--actions-height,6rem)+0.75rem)]')
    expect(classes).not.toContain('scroll-pb-[calc(var(--actions-height,6rem)+0.75rem)]')
  })
})
