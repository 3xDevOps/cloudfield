import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AppShell } from '@/components/shell/app-shell'
import type * as apiModule from '@/lib/api'
import { api } from '@/lib/api'
import type { AssistantStatus } from '@/lib/assistant-types'
import type { AttentionItem, AttentionQuestion, QuestionPicture } from '@/lib/types'
import { useAsks, useOutdated } from '@/components/focus/decision'
import { useBatches, useSentAnswers } from '@/components/focus/group'
import { answeredHere, useAnswerRefusals } from '@/routes/needs-you/ask-card'
import { useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { alice, serverInfo, workspace } from '@/test/fixtures'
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
  useOutdated.setState({}, true)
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
