import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { AppShell } from '@/components/shell/app-shell'
import { api } from '@/lib/api'
import type { AttentionItem, AttentionQuestion } from '@/lib/types'
import { asking, useAttention, wentAhead } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { hydrate } from '@/store/sync'
import { bob, fakeApi, run, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

Element.prototype.scrollIntoView = vi.fn()

const question = (over: Partial<AttentionQuestion>): AttentionQuestion => ({
  id: 'q-1',
  text: 'Merge #12 now?',
  source: 'ask',
  options: [{ id: 'wait', label: 'Wait for the review' }, { id: 'merge', label: 'Merge now' }],
  pick: 'merge',
  reason: 'checks are green',
  default: 'wait',
  deadline: '2026-12-04T15:00:00Z',
  urgency: 'soon',
  state: 'open',
  ...over,
})

const ask = (run_id: string, q: AttentionQuestion, reason = 'Asks you, and works on with its default meanwhile'): AttentionItem => ({
  kind: 'ask', run_id, workspace_id: workspace.id, title: `session ${run_id}`, harness: 'claude', reason, since: '2026-12-04T13:00:00Z', question: q,
})

async function showNeedsYou(items: AttentionItem[], defaulted: AttentionItem[] = [], width = 1280) {
  atViewport(width, width < 768 ? { pointer: 'coarse' } : undefined)
  localStorage.clear()
  useStore.getState().setOnboarded(true)
  await hydrate(useStore, fakeApi({ workspaceListFull: vi.fn(async () => [workspace]) }))
  useStore.setState({
    runs: {},
    route: { name: 'needs-you', params: {} },
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events'], local: [] },
  })
  const list = vi.spyOn(api, 'attentionList').mockResolvedValue({ items, defaulted })
  onTestFinished(() => {
    list.mockRestore()
    useAttention.setState({ items: null, defaulted: undefined })
  })
  render(<AppShell />)
  return within(await screen.findByRole('list', { name: 'Needs you' }))
}

describe('a session\'s question in Needs you', () => {
  it('shows the question, its pick, default and deadline, and answers with one button per option', async () => {
    const answer = vi.spyOn(api, 'questionAnswer').mockResolvedValue({ state: 'answered' })
    onTestFinished(() => answer.mockRestore())
    const cards = await showNeedsYou([ask('run_a', question({}))])
    const card = within(cards.getByRole('group', { name: 'session run_a: Merge #12 now?' }))
    expect(card.getByText('Merge #12 now?')).toBeDefined()
    expect(card.getByText(/checks are green/)).toBeDefined()
    expect(card.getByText(/if nobody answers/)).toBeDefined()
    expect(card.getByRole('button', { name: 'Merge now' }).className).toMatch(/ bg-action /)
    expect(card.getByRole('button', { name: 'Wait for the review' }).className).not.toMatch(/ bg-action /)
    fireEvent.click(card.getByRole('button', { name: 'Wait for the review' }))
    await waitFor(() => expect(answer).toHaveBeenCalledWith('q-1', { option_id: 'wait' }))
    expect(await card.findByText('Answered')).toBeDefined()
  })

  it('answers in words, and shows the server\'s refusal as it is', async () => {
    const refusal = 'question.answer: session run_a belongs to Ada and nobody controls it, so its questions are theirs to answer; ask them, or take control in the dashboard'
    const answer = vi.spyOn(api, 'questionAnswer').mockRejectedValue(new Error(refusal))
    onTestFinished(() => answer.mockRestore())
    const cards = await showNeedsYou([ask('run_a', question({ in_person: true }))])
    const card = within(cards.getByRole('group', { name: 'session run_a: Merge #12 now?' }))
    expect(card.getByText(/Only you can answer/)).toBeDefined()
    fireEvent.click(card.getByRole('button', { name: 'Answer in words' }))
    fireEvent.change(card.getByRole('textbox', { name: 'Answer to session run_a' }), { target: { value: 'rebase first' } })
    fireEvent.click(card.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(answer).toHaveBeenCalledWith('q-1', { text: 'rebase first' }))
    expect((await card.findByRole('alert')).textContent).toBe(refusal)
  })

  it('offers no answer while another member controls the session', async () => {
    const cards = await showNeedsYou([ask('run_a', question({}))])
    useStore.getState().upsertRun(run({ id: 'run_a', controller_member_id: bob.id }))
    const card = within(cards.getByRole('group', { name: 'session run_a: Merge #12 now?' }))
    expect(await card.findByText(/controls this session, so the question is theirs to answer/)).toBeDefined()
    expect(card.queryByRole('button', { name: 'Merge now' })).toBeNull()
    expect(card.getByRole('button', { name: 'Open session' })).toBeDefined()
  })

  it('dismisses a question of a session that ended, which nothing reads', async () => {
    const dismiss = vi.spyOn(api, 'questionDismiss').mockResolvedValue({ state: 'dismissed' })
    onTestFinished(() => dismiss.mockRestore())
    const cards = await showNeedsYou([ask('run_e', question({ ended: true }), 'Asked you before it ended')])
    const card = within(cards.getByRole('group', { name: 'session run_e: Merge #12 now?' }))
    expect(card.getByText(/nothing reads an answer now/)).toBeDefined()
    expect(card.queryByRole('button', { name: 'Merge now' })).toBeNull()
    fireEvent.click(card.getByRole('button', { name: 'Dismiss' }))
    await waitFor(() => expect(dismiss).toHaveBeenCalledWith('q-1'))
    expect(await card.findByText('Dismissed')).toBeDefined()
  })

  it('lists what went ahead on its default, and sends a different answer late', async () => {
    const answer = vi.spyOn(api, 'questionAnswer').mockResolvedValue({ state: 'answered_late' })
    onTestFinished(() => answer.mockRestore())
    const went = { ...ask('run_d', question({ id: 'q-2', state: 'defaulted' }), 'Went ahead on its default: Wait for the review'), since: new Date().toISOString() }
    await showNeedsYou([ask('run_a', question({}))], [went], 390)
    const section = within(screen.getByRole('region', { name: /Went ahead on their default · 1/ }))
    const card = within(section.getByRole('group', { name: 'session run_d: Merge #12 now?' }))
    expect(card.getByText(/Went ahead with:/)).toBeDefined()
    expect(card.queryByRole('button', { name: 'Merge now' })).toBeNull()
    fireEvent.click(card.getByRole('button', { name: 'Send a different answer' }))
    expect(card.queryByRole('button', { name: 'Wait for the review' })).toBeNull()
    fireEvent.click(card.getByRole('button', { name: 'Merge now' }))
    await waitFor(() => expect(answer).toHaveBeenCalledWith('q-2', { option_id: 'merge' }))
    expect(await card.findByText('Sent: the session reads it after its default')).toBeDefined()
  })
})

describe('went ahead and asking', () => {
  it('lists only what defaulted since the last look, and counts no defaulted question', () => {
    const old = { ...ask('run_a', question({ state: 'defaulted' })), since: '2026-12-04T10:00:00Z' }
    const fresh = { ...ask('run_b', question({ id: 'q-2', state: 'defaulted' })), since: '2026-12-04T12:00:00Z' }
    expect(wentAhead([old, fresh], Date.parse('2026-12-04T11:00:00Z'))).toEqual([fresh])
    expect(wentAhead(undefined, 0)).toEqual([])
    const permission: AttentionItem = { kind: 'permission', run_id: 'run_a', workspace_id: workspace.id, title: 't', harness: 'claude', reason: 'Permission requested' }
    const failed: AttentionItem = { ...permission, kind: 'failed', reason: 'Agent reported failure' }
    expect(asking([failed, ask('run_a', question({})), permission]).map((item) => item.kind)).toEqual(['permission', 'ask', 'failed'])
  })
})
