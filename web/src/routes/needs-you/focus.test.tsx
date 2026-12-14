import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { AppShell } from '@/components/shell/app-shell'
import { api, ApiError } from '@/lib/api'
import type { AttentionItem, AttentionQuestion, QuestionPicture } from '@/lib/types'
import { useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { hydrate } from '@/store/sync'
import { fakeApi, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

Element.prototype.scrollIntoView = vi.fn()

const picture = (option: string, viewport: 'desktop' | 'phone'): QuestionPicture => ({
  packet_id: `pkt-${option}`, artifact_id: `art-${option}-${viewport}`, viewport, caption: `${option} at ${viewport} size`, alt: `${option} chart, ${viewport}`, revision: '7bd31ae0', verified: true,
})

const chart: AttentionQuestion = {
  id: 'q-chart',
  version: 2,
  group: { id: 'insights' },
  text: 'How should Insights show session activity?',
  source: 'ask',
  options: ['a', 'b', 'c'].map((id, index) => ({ id, label: ['Daily bars', 'Hourly map', 'Trend line'][index], pictures: [picture(id, 'desktop'), picture(id, 'phone')] })),
  pick: 'b',
  reason: 'Peak hours are easy to spot.',
  default: 'a',
  deadline: '2026-12-04T16:00:00Z',
  urgency: 'soon',
  state: 'open',
}
const weekStart: AttentionQuestion = {
  id: 'q-week', version: 1, group: { id: 'insights' }, text: 'Which day starts the week?', source: 'ask',
  options: [{ id: 'mon', label: 'Monday' }, { id: 'sun', label: 'Sunday' }], urgency: 'blocking', in_person: true, state: 'open',
}
const paused: AttentionQuestion = {
  id: 'q-paused', version: 1, group: { id: 'insights' }, text: 'Include paused sessions?', source: 'ask',
  options: [{ id: 'yes', label: 'Yes' }, { id: 'no', label: 'No' }], urgency: 'fyi', state: 'open',
}
const plain: AttentionQuestion = { id: 'q-plain', text: 'Merge #12 now?', source: 'ask', options: [{ id: 'merge', label: 'Merge now' }], urgency: 'soon', state: 'open' }

const ask = (runID: string, q: AttentionQuestion): AttentionItem => ({
  kind: 'ask', run_id: runID, workspace_id: workspace.id, title: `session ${runID}`, harness: 'claude', reason: 'Asks you', since: '2026-12-04T13:00:00Z', question: q,
})
const permission: AttentionItem = { kind: 'permission', run_id: 'run_a', workspace_id: workspace.id, title: 'session run_a', harness: 'claude', reason: 'Permission requested' }

const all = [permission, ask('run_a', chart), ask('run_a', weekStart), ask('run_a', paused), ask('run_b', plain)]

async function showNeedsYou(items: AttentionItem[], focus?: string) {
  atViewport(1280)
  localStorage.clear()
  useStore.getState().setOnboarded(true)
  await hydrate(useStore, fakeApi({ workspaceListFull: vi.fn(async () => [workspace]) }))
  useStore.setState({
    runs: {},
    route: { name: 'needs-you', params: focus ? { question: focus } : {} },
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events'], local: [] },
  })
  const list = vi.spyOn(api, 'attentionList').mockResolvedValue({ items })
  const download = vi.spyOn(api, 'devArtifactDownload').mockResolvedValue(new Blob(['png']))
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn((blob: Blob) => `blob:${blob.size}`), revokeObjectURL: vi.fn() }))
  onTestFinished(() => {
    list.mockRestore()
    download.mockRestore()
    useAttention.setState({ items: null, error: undefined })
  })
  render(<AppShell />)
  return { list }
}

const answer = () => {
  const spy = vi.spyOn(api, 'questionAnswer')
  onTestFinished(() => spy.mockRestore())
  return spy
}

async function openChart() {
  await showNeedsYou(all, 'q-chart')
  return within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
}

describe('Focus in Needs you', () => {
  it('lists a session\'s decisions as one group, the blocker first, beside its plain questions and a permission it also waits on', async () => {
    await showNeedsYou(all)
    const cards = within(await screen.findByRole('list', { name: 'Needs you' }))
    const group = within(cards.getByRole('group', { name: 'Decisions for session run_a' }))
    expect(group.getByText('Blocks work')).toBeDefined()
    expect(group.getByText('Which day starts the week?')).toBeDefined()
    expect(group.getByText('Only you can answer')).toBeDefined()
    expect(group.getByRole('button', { name: `Review ${chart.text}` })).toBeDefined()
    expect(group.getByText('3 options · 6 pictures')).toBeDefined()
    expect(group.getByRole('button', { name: `Review ${paused.text}` })).toBeDefined()
    expect(cards.getByRole('group', { name: 'session run_b: Merge #12 now?' })).toBeDefined()
    expect(cards.getAllByRole('group', { name: /session run_a/ })).toHaveLength(2)

    fireEvent.click(group.getByRole('button', { name: 'Review blocker' }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { question: 'q-week' } })
  })

  it('shows the pick\'s pictures, and choosing an option or a size sends nothing', async () => {
    const send = answer()
    const view = await openChart()
    expect(view.getByText('Agent picks B')).toBeDefined()
    expect(view.getByText('2 of 3')).toBeDefined()
    const options = within(view.getByRole('radiogroup', { name: `Options for ${chart.text}` }))
    expect(options.getAllByRole('radio').map((radio) => radio.getAttribute('aria-label'))).toEqual(['A, Daily bars', 'B, Hourly map', 'C, Trend line'])
    expect(options.getByRole('radio', { name: 'B, Hourly map' }).getAttribute('aria-checked')).toBe('true')
    expect(await view.findByRole('img', { name: 'b chart, desktop' })).toBeDefined()

    fireEvent.click(options.getByRole('radio', { name: 'C, Trend line' }))
    const sizes = within(view.getByRole('radiogroup', { name: 'Picture size' }))
    fireEvent.click(sizes.getByRole('radio', { name: 'Phone' }))
    expect(await view.findByRole('img', { name: 'c chart, phone' })).toBeDefined()
    fireEvent.click(sizes.getByRole('radio', { name: 'Compare desktop and phone' }))
    expect(await view.findByRole('img', { name: 'c chart, desktop' })).toBeDefined()
    expect(view.getByRole('img', { name: 'c chart, phone' })).toBeDefined()
    expect(view.getAllByText(/^Default at .+ · A \(Daily bars\)$/)).toHaveLength(2)
    expect(send).not.toHaveBeenCalled()
  })

  it('confirms the chosen option with the version shown, then shows the receipt on the group', async () => {
    const send = answer().mockResolvedValue({ state: 'answered', version: 2 })
    const view = await openChart()
    fireEvent.click(view.getByRole('radio', { name: 'C, Trend line' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm C/ }))
    await waitFor(() => expect(send).toHaveBeenCalledWith('q-chart', { option_id: 'c' }, { version: 2, idempotency_key: expect.any(String) }))
    await waitFor(() => expect(useStore.getState().route).toEqual({ name: 'needs-you', params: {} }))
    expect(await screen.findByText('Answer sent to the session')).toBeDefined()
  })

  it('retries a failed answer under the same key, and shows the server\'s words', async () => {
    const send = answer().mockRejectedValueOnce(new Error('session is not running')).mockResolvedValue({ state: 'answered' })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('Could not send your answer')).toBeDefined()
    expect(view.getByText('session is not running')).toBeDefined()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    await waitFor(() => expect(send).toHaveBeenCalledTimes(2))
    expect(send.mock.calls[1][2]!.idempotency_key).toBe(send.mock.calls[0][2]!.idempotency_key)
  })

  it('asks for a fresh choice when the decision changed, and says when it was answered elsewhere', async () => {
    const send = answer()
      .mockRejectedValueOnce(new ApiError(200, 'question q-chart is at version 3', -32003, { reason: 'version_changed' }))
      .mockRejectedValueOnce(new ApiError(200, 'question q-chart is already answered', -32003))
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: /Confirm B/ }))
    expect(await view.findByText('This decision changed. Review it again.')).toBeDefined()
    expect(view.getByRole('radio', { name: 'B, Hourly map' }).getAttribute('aria-checked')).toBe('false')
    expect(view.getByRole('button', { name: 'Choose an option or answer in words.' })).toHaveProperty('disabled', true)

    fireEvent.click(view.getByRole('radio', { name: 'A, Daily bars' }))
    fireEvent.click(view.getByRole('button', { name: /Confirm A/ }))
    expect(await view.findByText('This decision was answered elsewhere.')).toBeDefined()
    expect(view.queryByRole('button', { name: /Confirm/ })).toBeNull()
    expect(send).toHaveBeenCalledTimes(2)
  })

  it('clears the choice when the asker replaces the pictures while they are open', async () => {
    const view = await openChart()
    expect(view.getByRole('radio', { name: 'B, Hourly map' }).getAttribute('aria-checked')).toBe('true')
    act(() => useAttention.setState({ items: all.map((item) => (item.question?.id === 'q-chart' ? ask('run_a', { ...chart, version: 3 }) : item)) }))
    expect(await view.findByText('New pictures are ready. Review them before confirming.')).toBeDefined()
    expect(view.getByRole('radio', { name: 'B, Hourly map' }).getAttribute('aria-checked')).toBe('false')
  })

  it('keeps words a person started while they look at another decision, and sends them with the version', async () => {
    const send = answer().mockResolvedValue({ state: 'answered' })
    const view = await openChart()
    fireEvent.click(view.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(view.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'Use B\'s layout with A\'s headline.' } })
    fireEvent.click(view.getByRole('button', { name: 'Back to decisions for session run_a' }))
    fireEvent.click(await screen.findByRole('button', { name: `Review ${chart.text}` }))
    const again = within(await screen.findByRole('region', { name: `Review ${chart.text}` }))
    fireEvent.click(again.getByRole('button', { name: 'Answer in words' }))
    expect(again.getByRole('textbox', { name: 'Answer to session run_a' })).toHaveProperty('value', 'Use B\'s layout with A\'s headline.')
    fireEvent.click(again.getByRole('button', { name: 'Send answer' }))
    await waitFor(() => expect(send).toHaveBeenCalledWith('q-chart', { text: 'Use B\'s layout with A\'s headline.' }, { version: 2, idempotency_key: expect.any(String) }))
  })
})
