import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { Profiler } from 'react'
import { StatusPill, StatusWatch, useStatus } from '@/components/shell/status-pill'
import { api } from '@/lib/api'
import type { AttentionItem, Run } from '@/lib/types'
import { useAnswerRefusals } from '@/routes/needs-you/ask-card'
import { refreshAttention, useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { hydrate } from '@/store/sync'
import { attentionMention, fakeApi, run, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

Element.prototype.scrollIntoView = vi.fn()

const asking = run({ id: 'run_ask', task: 'set up the database', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which database?' })
const failed = run({ id: 'run_failed', task: 'ship the invoice export', status: 'needs-attention', state: 'failed', outcome_unseen: true })
const working = run({ id: 'run_work', task: 'rewrite the checkout flow' })

const question: AttentionItem = {
  workspace_id: workspace.id, harness: 'claude', since: '2026-08-14T10:02:00Z',
  kind: 'question', run_id: 'run_ask', title: 'set up the database', reason: 'Question from the agent',
  request: { id: 'req_db', kind: 'question', title: 'Which database?', options: [{ id: 'pg', label: 'Postgres' }, { id: 'lite', label: 'SQLite' }] },
}

const failure: AttentionItem = {
  workspace_id: workspace.id, harness: 'claude', since: '2026-08-14T10:03:00Z',
  kind: 'failed', run_id: 'run_failed', title: 'ship the invoice export', reason: 'Agent reported failure',
}

async function setup(runs: Run[], items: AttentionItem[] = []) {
  useStore.getState().setOnboarded(true)
  await hydrate(useStore, fakeApi({ workspaceListFull: vi.fn(async () => [workspace]) }))
  useStore.setState({
    runs: Object.fromEntries(runs.map((r) => [r.id, toRecord(r)])),
    activeWorkspace: '',
    ownerFilter: '',
    connection: 'live',
    route: { name: 'board', params: {} },
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events'], local: [] },
  })
  const list = vi.spyOn(api, 'attentionList').mockResolvedValue({ items })
  onTestFinished(() => {
    list.mockRestore()
    useAttention.setState({ items: null })
    useStatus.setState({ open: false, arrival: undefined })
  })
}

const pill = () => screen.getByRole('button', { name: /^Status: / })

describe('status pill', () => {
  it('counts what needs you, what failed and what works, most urgent first', async () => {
    await setup([asking, failed, working])
    render(<><StatusWatch /><StatusPill /></>)
    expect(pill().getAttribute('aria-label')).toBe('Status: 2 need you. 1 failed. 1 working')
    expect(pill().textContent).toBe('2 need you1 failed1 working')
  })

  it('reads All quiet when nothing works or waits, and keeps only the numbers when compact', async () => {
    await setup([])
    const { unmount } = render(<><StatusWatch /><StatusPill compact /></>)
    expect(pill().getAttribute('aria-label')).toBe('Status: All quiet')
    unmount()

    await setup([asking, working])
    render(<><StatusWatch /><StatusPill compact /></>)
    expect([...pill().querySelectorAll('[data-slot=state-badge]')].map((badge) => badge.textContent)).toEqual(['1 needs you', '1 working'])
    expect([...pill().querySelectorAll('.sr-only')].map((words) => words.textContent)).toEqual([' needs you', ' working'])
  })

  it('keeps only the most urgent count where room is short, and every count in its name', async () => {
    await setup([asking, failed, working])
    render(<><StatusWatch /><StatusPill compact urgent /></>)
    expect([...pill().querySelectorAll('[data-slot=state-badge]')].map((badge) => badge.textContent)).toEqual(['2 need you'])
    expect(pill().getAttribute('aria-label')).toBe('Status: 2 need you. 1 failed. 1 working')
  })

  it('shows a session that starts needing you for six seconds, announced once, and never takes focus', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    onTestFinished(() => { vi.useRealTimers() })
    await setup([working])
    render(<><StatusWatch /><StatusPill /></>)
    const before = document.activeElement
    act(() => useStore.getState().upsertRun({ ...working, status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which branch?' }))

    expect(screen.getByRole('status').textContent).toBe('rewrite the checkout flow: Needs you')
    expect(pill().parentElement!.textContent).toContain('rewrite the checkout flow')
    expect(document.activeElement).toBe(before)
    act(() => { vi.advanceTimersByTime(6000) })
    expect(screen.getByRole('status').textContent).toBe('')
    expect(pill().parentElement!.textContent).not.toContain('rewrite the checkout flow')
  })

  it('opens from its shortcut, answers what needs you in place, and Escape returns to the pill', async () => {
    const respond = vi.spyOn(api, 'runInputRespond').mockResolvedValue({ status: 'answered' })
    onTestFinished(() => respond.mockRestore())
    await setup([asking, failed, working], [question, failure])
    render(<><StatusWatch /><StatusPill /></>)

    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ', altKey: true })
    const panel = within(await screen.findByRole('dialog', { name: 'Status' }))
    expect(panel.getByRole('heading', { name: /Needs you/ })).toBeDefined()
    expect(panel.getByRole('button', { name: /rewrite the checkout flow/ })).toBeDefined()
    expect(panel.getByRole('button', { name: /ship the invoice export/ })).toBeDefined()
    await waitFor(() => expect(document.activeElement?.closest('[role=dialog]')).not.toBeNull())

    fireEvent.click(await panel.findByRole('button', { name: 'Postgres' }))
    await waitFor(() => expect(respond).toHaveBeenCalledWith('run_ask', 'req_db', 'pg', undefined))

    fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(document.activeElement).toBe(pill())
  })

  it('keeps a refused answer in view once its question leaves the list, and is not All quiet while it shows', async () => {
    const answer = vi.spyOn(api, 'questionAnswer').mockRejectedValue(new Error('question.answer: answered by Bob first'))
    onTestFinished(() => {
      answer.mockRestore()
      useAnswerRefusals.setState({}, true)
    })
    const ask: AttentionItem = {
      workspace_id: workspace.id, harness: 'claude', since: '2026-08-14T10:02:00Z', kind: 'ask', run_id: 'run_ask', title: 'set up the database',
      reason: 'Question from the agent', question: { id: 'q_db', text: 'Which database?', source: 'needs-input', urgency: 'blocking', state: 'open', options: [{ id: 'pg', label: 'Postgres' }] },
    }
    await setup([asking], [ask])
    render(<><StatusWatch /><StatusPill /></>)
    fireEvent.click(pill())
    const panel = within(await screen.findByRole('dialog', { name: 'Status' }))
    fireEvent.click(await panel.findByRole('button', { name: /Postgres/ }))
    await waitFor(() => expect(useAnswerRefusals.getState().q_db).toBeDefined())

    vi.mocked(api.attentionList).mockResolvedValue({ items: [] })
    await act(() => refreshAttention())
    act(() => useStore.getState().upsertRun({ ...asking, status: 'running', state: 'working', reason: undefined }))
    expect((await panel.findByText('Your answer to set up the database')).closest('[role=alert]')!.textContent).toContain('answered by Bob first')

    act(() => useStore.setState({ runs: {} }))
    expect(panel.getByText('Your answer to set up the database')).toBeDefined()
    expect(panel.queryByText('All quiet')).toBeNull()
  })

  it('counts a mention and shows its card, with nothing else waiting or working', async () => {
    await setup([])
    vi.mocked(api.attentionList).mockResolvedValue({ items: [], mentions: [attentionMention()] })
    onTestFinished(() => useAttention.setState({ mentions: [] }))
    render(<><StatusWatch /><StatusPill /></>)
    await act(() => refreshAttention())
    expect(pill().getAttribute('aria-label')).toBe('Status: 1 needs you')
    fireEvent.click(pill())
    const panel = within(await screen.findByRole('dialog', { name: 'Status' }))
    expect(panel.getByRole('heading', { name: /^Needs you\s*1$/ })).toBeDefined()
    expect(panel.getByRole('heading', { level: 4, name: /^Mentions\s*1$/ })).toBeDefined()
    expect(panel.queryByText('All quiet')).toBeNull()
    fireEvent.click(within(panel.getByRole('group', { name: 'Bob mentioned you' })).getByRole('button', { name: 'Open' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(useStore.getState().route.params).toMatchObject({ runId: 'run_1', message: 'message_1' })
  })

  it('closes the phone sheet from its shortcut, as it opens it', async () => {
    atViewport(360)
    await setup([working])
    render(<><StatusWatch /><StatusPill compact urgent /></>)
    fireEvent.keyDown(document.body, { key: 'j', code: 'KeyJ', altKey: true })
    await screen.findByRole('dialog', { name: 'Status' })
    await waitFor(() => expect(document.activeElement?.closest('[role=dialog]')).not.toBeNull())

    fireEvent.keyDown(document.activeElement!, { key: 'j', code: 'KeyJ', altKey: true })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('names nothing quiet before the sessions list loads, and the panel shows why it has not', async () => {
    await setup([])
    useStore.setState({ hydrated: false, hydrationError: 'connection refused' })
    render(<><StatusWatch /><StatusPill /></>)
    expect(pill().getAttribute('aria-label')).toBe('Status: Loading sessions')
    expect(pill().textContent).not.toContain('All quiet')

    fireEvent.click(pill())
    const panel = within(await screen.findByRole('dialog', { name: 'Status' }))
    expect(panel.getByRole('alert').textContent).toContain('connection refused')
    expect(panel.queryByText('All quiet')).toBeNull()
  })

  it('draws no arrival flag on a phone, where it would run off the screen, and still announces it', async () => {
    atViewport(360, { pointer: 'coarse' })
    await setup([working])
    render(<><StatusWatch /><StatusPill compact urgent /></>)
    act(() => useStore.getState().upsertRun({ ...working, status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which branch?' }))

    expect(screen.getByRole('status').textContent).toBe('rewrite the checkout flow: Needs you')
    expect(pill().parentElement!.textContent).not.toContain('rewrite the checkout flow')
  })

  it('opens from its shortcut in a text field on Windows and Linux, and closes on a link to the page on screen', async () => {
    await setup([working])
    render(<><StatusWatch /><input aria-label="Note" /><StatusPill /></>)

    const field = screen.getByRole('textbox', { name: 'Note' })
    field.focus()
    fireEvent.keyDown(field, { key: 'j', code: 'KeyJ', altKey: true })
    const panel = within(await screen.findByRole('dialog', { name: 'Status' }))

    fireEvent.click(panel.getByRole('button', { name: 'Open Home' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(useStore.getState().route.name).toBe('board')
  })

  it('leaves AltGr and J to a text field on Linux, where it types a letter', async () => {
    await setup([working])
    render(<><StatusWatch /><input aria-label="Note" /><StatusPill /></>)

    const field = screen.getByRole('textbox', { name: 'Note' })
    field.focus()
    fireEvent.keyDown(field, { key: 'í', code: 'KeyJ', modifierAltGraph: true })
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('does not render again for a store change that leaves its numbers alone', async () => {
    await setup([asking, working])
    const renders = vi.fn()
    render(<><StatusWatch /><Profiler id="pill" onRender={renders}><StatusPill /></Profiler></>)
    renders.mockClear()

    act(() => useStore.setState({ sidebarWidth: 300 }))
    act(() => useStore.getState().upsertRun({ ...working, task: 'rewrite the checkout flow again' }))
    expect(renders).not.toHaveBeenCalled()

    act(() => useStore.getState().upsertRun(run({ id: 'run_more', task: 'add retries' })))
    expect(renders).toHaveBeenCalled()
    expect(pill().getAttribute('aria-label')).toBe('Status: 1 needs you. 2 working')
  })
})
