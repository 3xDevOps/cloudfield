import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { defaultLabel, OpenTarget } from '@/components/assistant/screens/open-button'
import { OrderList } from '@/components/assistant/screens/order-list'
import { RecommendBeside, RecommendLine } from '@/components/assistant/screens/recommend-line'
import { AssistantSheet } from '@/components/assistant/suggestion'
import { api } from '@/lib/api'
import type * as apiModule from '@/lib/api'
import type { SessionScreen } from '@/lib/session-types'
import type { AttentionItem, AttentionQuestion } from '@/lib/types'
import { useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { alice, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

Element.prototype.scrollIntoView = vi.fn()

const question = (id: string, text: string, over: Partial<AttentionQuestion> = {}): AttentionQuestion => ({
  id, version: 1, text, source: 'ask', urgency: 'soon', state: 'open', answers: true,
  options: [{ id: 'keep', label: 'Keep the column' }, { id: 'drop', label: 'Drop the column' }], ...over,
})
const ask = (q: AttentionQuestion, title = 'Checkout redesign'): AttentionItem => ({
  kind: 'ask', run_id: 'run_a', workspace_id: workspace.id, title, harness: 'claude', reason: 'Asks you', since: '2026-12-04T13:00:00Z', question: q,
})
const listed = (...items: AttentionItem[]) => act(() => useAttention.setState({ items }))
const onPhone = ({ children }: { children: ReactNode }) => <AssistantSheet.Provider value>{children}</AssistantSheet.Provider>

beforeEach(() => {
  useStore.setState({
    ...useStore.getInitialState(),
    info: serverInfo, members: { [alice.id]: alice }, workspaces: { [workspace.id]: workspace }, hydrated: true,
    route: { name: 'board', params: {} }, assistantOpen: true, onboarded: true,
  }, true)
})

afterEach(() => {
  cleanup()
  useAttention.setState({ items: null, error: undefined })
})

describe('RecommendLine', () => {
  const recommend: SessionScreen = { request_id: 'prs-1', kind: 'recommend', state: 'shown', workspace_id: workspace.id,
    reason: 'the migration is reversible', question_ids: ['q-1'], option: 'drop' }

  it('names the option by its letter on the session’s question and opens it', () => {
    listed(ask(question('q-1', 'Drop the legacy column?')))
    const { container } = render(<RecommendLine screen={recommend} />)
    expect(container.textContent).toContain('The Assistant recommends B on “Checkout redesign”’s question, because the migration is reversible')
    expect(screen.getByText('B').className).toContain('text-text')
    fireEvent.click(screen.getByRole('button', { name: 'Open question' }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { question: 'q-1' } })
  })

  it('says none of the options for a recommend of none', () => {
    listed(ask(question('q-1', 'Drop the legacy column?')))
    const { container } = render(<RecommendLine screen={{ ...recommend, option: 'none' }} />)
    expect(container.textContent).toContain('The Assistant recommends none of the options on “Checkout redesign”’s question')
  })

  it('names an option whose own id is none by its letter', () => {
    listed(ask(question('q-1', 'Change the config?', { options: [{ id: 'none', label: 'Leave unchanged' }, { id: 'drop', label: 'Drop it' }] })))
    const { container } = render(<RecommendLine screen={{ ...recommend, option: 'none' }} />)
    expect(container.textContent).toContain('The Assistant recommends A on')
  })

  it('says the question changed once it is at another version than the one recommended on', () => {
    listed(ask(question('q-1', 'Drop the legacy column?', { version: 2 })))
    render(<RecommendLine screen={{ ...recommend, version: 1 }} />)
    expect(screen.getByText('The question changed since this recommendation.')).toBeTruthy()
    expect(screen.queryByText('Answered')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Open question' })).toBeNull()
  })

  it('says nothing of the question before Needs you was read', () => {
    render(<RecommendLine screen={recommend} />)
    expect(screen.queryByText('Answered')).toBeNull()
  })

  it('says Answered once the question left Needs you', () => {
    listed()
    render(<RecommendLine screen={recommend} />)
    expect(screen.getByText('Answered')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Open question' })).toBeNull()
  })
})

describe('RecommendBeside', () => {
  it('draws the viewer’s own Assistant’s option beside the question, or none of the options', () => {
    const { rerender, container } = render(<RecommendBeside question={question('q-1', 'Drop it?', { recommends: 'drop' })} />)
    expect(container.textContent).toBe('Your Assistant recommends B')
    rerender(<RecommendBeside question={question('q-1', 'Drop it?', { recommends: 'none' })} />)
    expect(screen.getByText('Your Assistant recommends none of the options')).toBeTruthy()
    rerender(<RecommendBeside question={question('q-1', 'Drop it?', { recommends: 'none', options: [{ id: 'none', label: 'Leave unchanged' }] })} />)
    expect(container.textContent).toBe('Your Assistant recommends A')
    rerender(<RecommendBeside question={question('q-1', 'Drop it?')} />)
    expect(container.innerHTML).toBe('')
  })
})

describe('OrderList', () => {
  const order: SessionScreen = { request_id: 'prs-2', kind: 'order', state: 'shown', workspace_id: workspace.id,
    reason: 'These block the release.', question_ids: ['q-1', 'q-2', 'q-3'],
    lines: ['Migration order for the orders table', 'Button colour on checkout', 'Copy on the empty cart'] }

  it('counts the questions still in Needs you, marks the rest answered, and a row opens its decision', () => {
    listed(ask(question('q-1', 'Which migration first?')), ask(question('q-3', 'Which copy?')))
    render(<OrderList screen={order} />)
    expect(screen.getByText('2 to answer')).toBeTruthy()
    expect(screen.getByText('Answered', { exact: true })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Start' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /Copy on the empty cart/ }))
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { question: 'q-3' } })
  })

  it('on a phone, Start shows one decision a screen with Next and Back, and the header counts what is left and new', () => {
    listed(ask(question('q-1', 'Which migration first?')), ask(question('q-2', 'Which button colour?')), ask(question('q-3', 'Which copy?')))
    render(<OrderList screen={order} />, { wrapper: onPhone })
    fireEvent.click(screen.getByRole('button', { name: 'Start' }))
    expect(screen.getByRole('status').textContent).toBe('3 left')
    expect(screen.getByText('Which migration first?')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Next' }))
    expect(screen.getByText('Which button colour?')).toBeTruthy()
    listed(ask(question('q-2', 'Which button colour?')), ask(question('q-3', 'Which copy?')), ask(question('q-9', 'Rename the branch?'), 'Docs'))
    expect(screen.getAllByRole('status').some((node) => node.textContent === '2 left / 1 new')).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'Back' }))
    expect(screen.getAllByText('Answered').length).toBeGreaterThan(0)
  })

  it('on a phone, an answer whose reply lands after Next leaves the next question shown', async () => {
    let reply: (result: { state: 'answered'; version: number }) => void = () => {}
    vi.mocked(api.questionAnswer).mockImplementation(() => new Promise((resolve) => { reply = resolve }))
    const rest = [ask(question('q-2', 'Which button colour?')), ask(question('q-3', 'Which copy?'))]
    vi.mocked(api.attentionList).mockResolvedValue({ items: rest })
    listed(ask(question('q-1', 'Which migration first?', { pick: 'keep' })), ...rest)
    render(<OrderList screen={order} />, { wrapper: onPhone })
    fireEvent.click(screen.getByRole('button', { name: 'Start' }))
    expect(screen.queryByRole('button', { name: /^Back to / })).toBeNull()
    expect(screen.queryByText('1 of 1')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /^Confirm A/ }))
    expect(api.questionAnswer).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByRole('button', { name: 'Next' }))
    await act(async () => reply({ state: 'answered', version: 1 }))
    expect(screen.getByText('Which button colour?')).toBeTruthy()
    expect(screen.queryByText('3 to answer')).toBeNull()
  })
})

describe('OpenTarget', () => {
  const open = (target: SessionScreen['target'], over: Partial<SessionScreen> = {}): SessionScreen =>
    ({ request_id: 'prs-3', kind: 'open', state: 'shown', workspace_id: workspace.id, target, ...over })

  it('labels each target as the app names it when the Assistant gave no label', () => {
    expect(defaultLabel({ kind: 'session', run: 'run_a' })).toBe('Open session')
    expect(defaultLabel({ kind: 'pr', run: 'run_a' })).toBe('Open pull request')
    expect(defaultLabel({ kind: 'question', question: 'q-1' })).toBe('Open question')
    expect(['needs-you', 'memory', 'settings', 'insights', 'templates', 'workspace'].map((page) => defaultLabel({ kind: 'page', page })))
      .toEqual(['Open Needs you', 'Open Memory', 'Open Settings', 'Open Insights', 'Open Automations', 'Open workspace'])
  })

  it('opens a session view, and on a phone closes the Assistant first', () => {
    render(<OpenTarget screen={open({ kind: 'session', run: 'run_a', view: 'changes' }, { label: 'See the diff' })} />, { wrapper: onPhone })
    fireEvent.click(screen.getByRole('button', { name: 'See the diff' }))
    expect(useStore.getState().route.params).toMatchObject({ runId: 'run_a', view: 'changes' })
    expect(useStore.getState().assistantOpen).toBe(false)
  })

  it('opens the pull request link the server read, and on a phone closes the Assistant', () => {
    const opened = vi.spyOn(window, 'open').mockReturnValue(null)
    render(<OpenTarget screen={open({ kind: 'pr', run: 'run_a' }, { url: 'https://github.com/example/shop/pull/7' })} />, { wrapper: onPhone })
    fireEvent.click(screen.getByRole('button', { name: 'Open pull request' }))
    expect(opened).toHaveBeenCalledWith('https://github.com/example/shop/pull/7', '_blank', 'noopener,noreferrer')
    expect(useStore.getState().assistantOpen).toBe(false)
    opened.mockRestore()
  })

  it('opens a page of a workspace', () => {
    render(<OpenTarget screen={open({ kind: 'page', page: 'workspace', workspace: workspace.id })} />)
    fireEvent.click(screen.getByRole('button', { name: 'Open workspace' }))
    expect(useStore.getState().route).toEqual({ name: 'workspace', params: { workspaceId: workspace.id } })
  })
})
