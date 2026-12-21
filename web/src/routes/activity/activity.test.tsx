import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { MessageRow } from '@/components/messages/message-row'
import type { Api } from '@/lib/api'
import { eventLabel } from '@/lib/events'
import type { Event, RunMessage, TimelinePage, TimelineQuery } from '@/lib/types'
import { ActivityRoute } from '@/routes/activity'
import { EventFeed } from '@/routes/activity/event-feed'
import { RawEventsDialog } from '@/routes/run/raw-events'
import { olderFeed, openFeed } from '@/routes/team/sync'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { emptyFilters } from '@/store/timeline'
import { alice, bob, fakeApi, otherWorkspace, run, workspace } from '@/test/fixtures'
import { pickOption } from '@/test/select'
import { sizedViewport } from '@/test/virtual'

// Well past the 500-seq window, so the arithmetic is visible: an
// implementation that ignored the probe and started at zero would fail.
const head = 4200
const window = 500

const history: Event[] = [
  {
    id: 'evt_1',
    seq: 4198,
    time: '2026-08-14T10:03:00Z',
    workspace_id: workspace.id,
    run_id: 'run_1',
    actor_id: alice.id,
    type: 'workspace.timeline',
    payload: { kind: 'pause' },
  },
  {
    id: 'evt_2',
    seq: 4199,
    time: '2026-08-14T10:04:00Z',
    workspace_id: workspace.id,
    run_id: 'run_1',
    actor_id: bob.id,
    type: 'run.status',
    payload: { to: 'needs-attention', state: 'needs-you', reason: 'waiting on a question', status_seq: 2 },
  },
]

const olderHistory: Event[] = [
  {
    id: 'evt_0',
    seq: 3400,
    time: '2026-08-14T09:00:00Z',
    workspace_id: workspace.id,
    run_id: 'run_1',
    actor_id: alice.id,
    type: 'workspace.timeline',
    payload: { kind: 'resume' },
  },
]

// The reader pages forward only, so the view first asks for a page past the
// end: that answer carries the log head the window opens back from.
function feedApi(events = history) {
  return fakeApi({
    workspaceTimeline: vi.fn(async (q: TimelineQuery) => {
      const after = q.after_seq ?? 0
      if (after >= Number.MAX_SAFE_INTEGER) return { events: [], next_seq: head, more: false }
      if (after < head - window) return { events: olderHistory, next_seq: head - window, more: false }
      return { events, next_seq: head, more: false }
    }),
  })
}

function seed() {
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    activeWorkspace: workspace.id,
    members: { [alice.id]: alice, [bob.id]: bob },
    runs: { run_1: toRecord(run()), run_2: toRecord(run({ id: 'run_2', task: 'document the checkout API' })) },
    runMessages: {},
    messageLists: {},
    messageErrors: {},
    feed: [],
    feedFilters: emptyFilters,
    feedReadFor: emptyFilters,
    feedFloor: 0,
    feedCursor: 0,
    feedOlder: false,
    feedReached: 'nothing',
    feedRequest: 0,
    feedLoading: false,
    feedError: null,
    feedTruncated: false,
    feedOlderError: null,
    lastSeq: 0,
    route: { name: 'timeline', params: {} },
  })
}

/** The after_seq of every page request, ignoring the head probe. */
function windowsAsked(client: Api): number[] {
  return vi
    .mocked(client.workspaceTimeline)
    .mock.calls.map(([q]) => q.after_seq ?? 0)
    .filter((seq) => seq < Number.MAX_SAFE_INTEGER)
}

function message(over: Partial<RunMessage>): RunMessage {
  return {
    id: 'msg_1',
    workspace_id: workspace.id,
    from_run_id: 'run_1',
    to_run_id: 'run_2',
    kind: 'message',
    body: 'Start with the cart totals.',
    created_at: '2026-08-14T10:05:00Z',
    ...over,
  }
}

const mail: RunMessage[] = [
  message({ id: 'msg_3', kind: 'reply', correlation_id: 'msg_2', body: 'Integer cents.', created_at: '2026-08-14T10:07:00Z', acked_at: '2026-08-14T10:08:00Z' }),
  message({ id: 'msg_2', kind: 'question', from_run_id: 'run_2', to_run_id: 'run_1', body: 'Cents or decimals?', created_at: '2026-08-14T10:06:00Z', delivered_at: '2026-08-14T10:06:01Z' }),
  message({ id: 'msg_1' }),
]

async function openFilter() {
  fireEvent.click(await screen.findByRole('button', { name: /^Filter/ }))
  return screen.findByRole('dialog')
}

async function showMessages() {
  await openFilter()
  await pickOption(screen.getByLabelText('Show'), 'Agent messages')
}

beforeEach(() => sizedViewport())

describe('activity feed', () => {
  it('shows row-shaped placeholders while the first page loads', async () => {
    seed()
    useStore.setState({ feedLoading: true })
    render(<EventFeed client={feedApi()} raw={false} />)

    expect((await screen.findByRole('status', { name: 'Loading activity' })).querySelectorAll('[data-slot="skeleton"]')).toHaveLength(32)
  })

  it('reserves a session-link line in placeholders only for event types published with a run, or when a session is chosen', async () => {
    const placeholders = async (type: string, raw: boolean, runID = '') => {
      useStore.setState({ feedLoading: true, feedFilters: { ...emptyFilters, workspaceID: workspace.id, type, runID } })
      const { unmount } = render(<EventFeed client={feedApi()} raw={raw} />)
      const count = (await screen.findByRole('status', { name: 'Loading activity' }, { timeout: 3000 })).querySelectorAll('[data-slot="skeleton"]').length
      unmount()
      return count
    }
    seed()
    expect(await placeholders('server.update', false)).toBe(24)
    expect(await placeholders('server.update', true)).toBe(24)
    expect(await placeholders('run.status', false)).toBe(32)
    expect(await placeholders('run.status', true)).toBe(32)
    expect(await placeholders('coord.message', false)).toBe(24)
    expect(await placeholders('coord.message', true)).toBe(32)
    expect(await placeholders('workspace.presence', false)).toBe(24)
    expect(await placeholders('workspace.presence', false, 'run_1')).toBe(32)
  }, 30_000)

  it('claims no count before there is a workspace to read', () => {
    seed()
    useStore.setState({ workspaces: {}, activeWorkspace: '' })
    render(<ActivityRoute params={{}} client={feedApi()} />)
    expect(screen.getByRole('heading', { name: 'Activity' })).toBeDefined()
    expect(screen.queryByText(/entries|Loading…/)).toBeNull()
  })

  it('counts entries in the header only once the read shows them', async () => {
    let answer: (page: TimelinePage) => void = () => {}
    const page = new Promise<TimelinePage>((resolve) => { answer = resolve })
    const held = fakeApi({
      workspaceTimeline: vi.fn(async (q: TimelineQuery) =>
        (q.after_seq ?? 0) >= Number.MAX_SAFE_INTEGER ? { events: [], next_seq: head, more: false } : page),
    })
    seed()
    const { unmount } = render(<ActivityRoute params={{}} client={held} />)
    await vi.waitFor(() => expect(windowsAsked(held)).toEqual([head - window]))
    expect(screen.getByText('Loading…')).toBeDefined()
    expect(screen.queryByText(/entries/)).toBeNull()
    await act(async () => answer({ events: [], next_seq: head, more: false }))
    expect(await screen.findByText('0 entries')).toBeDefined()
    unmount()

    seed()
    render(<ActivityRoute params={{}} client={fakeApi({ workspaceTimeline: vi.fn(async () => { throw new Error('timeline read failed: 502') }) })} />)
    expect((await screen.findByRole('alert')).textContent).toContain('502')
    expect(screen.queryByText(/entries|Loading…/)).toBeNull()
  })

  it('keeps the count of the rows on screen while the same filters are read again', async () => {
    seed()
    render(<ActivityRoute params={{}} client={feedApi()} />)
    expect(await screen.findByText('2 entries')).toBeDefined()

    const held = fakeApi({ workspaceTimeline: vi.fn(() => new Promise<TimelinePage>(() => {})) })
    await act(async () => void openFeed(useStore, held))
    expect(useStore.getState().feedLoading).toBe(true)
    expect(screen.getByText('2 entries')).toBeDefined()
  })

  it('opens a window at the end of the log and lists it newest first', async () => {
    const client = feedApi()
    seed()
    render(<ActivityRoute params={{}} client={client} />)

    expect(await screen.findByText(/waiting on a question/)).toBeDefined()
    const rows = screen.getAllByRole('listitem')
    expect(rows[0].textContent).toContain('Needs you: waiting on a question')
    expect(rows[1].textContent).toContain('pause')
    expect(within(rows[0]).getByRole('img', { name: bob.display_name }).style.getPropertyValue('--member')).toBe(bob.color)
    expect(windowsAsked(client)).toEqual([head - window])
  })

  it('marks a state change with its status mark and leaves other rows without one', async () => {
    seed()
    render(<ActivityRoute params={{}} client={feedApi()} />)
    await screen.findByText(/waiting on a question/)
    const [status, pause] = screen.getAllByRole('listitem')
    expect(status.querySelector('[data-slot="status-mark"]')?.getAttribute('data-tone')).toBe('needs-you')
    expect(pause.querySelector('[data-slot="status-mark"]')).toBeNull()
  })

  it('labels a stored event without a state by its status alone', async () => {
    const old: Event = { ...history[1], id: 'evt_old', payload: { to: 'running', reason: 'agent resumed', status_seq: 0 } }
    seed()
    render(<ActivityRoute params={{}} client={feedApi([old])} />)
    const row = (await screen.findByText('Running')).closest('li')
    expect(row?.querySelector('[data-slot="status-mark"]')?.getAttribute('data-tone')).toBe('neutral')
  })

  it('renders retention metadata without a business-state mark and clears stale metadata', async () => {
    const deadline = '2026-08-21T10:04:00Z'
    const cause = 'Evidence preservation failed; cleanup will retry'
    const retention: Event = {
      ...history[1], id: 'evt_retention', type: 'run.retention', actor_id: '',
      payload: { container_retained_until: deadline, cleanup_pending: true, cleanup_error: cause },
    }
    seed()
    render(<ActivityRoute params={{}} client={feedApi([retention])} />)
    const row = (await screen.findByText(cause, { exact: false })).closest('li')
    expect(row).not.toBeNull()
    expect(row?.querySelector('[data-slot="status-mark"]')).toBeNull()
    expect(row?.querySelector(`time[datetime="${deadline}"]`)).not.toBeNull()
    expect(row?.querySelector('[data-slot="agent-glyph"]')).not.toBeNull()
    const record = useStore.getState().runs.run_1
    act(() => useStore.setState({ feed: [{ ...retention, payload: {} }] }))
    expect(screen.queryByText(cause, { exact: false })).toBeNull()
    expect(document.querySelector(`time[datetime="${deadline}"]`)).toBeNull()
    expect(useStore.getState().runs.run_1).toBe(record)
  })

  it('opens the run a row names on its terminal tab', async () => {
    seed()
    render(<ActivityRoute params={{}} client={feedApi()} />)
    const row = (await screen.findByText(/waiting on a question/)).closest('li') as HTMLElement
    const link = within(row).getByRole('button', { name: 'rewrite the checkout flow' })
    expect(link.getAttribute('title')).toBe('rewrite the checkout flow')
    fireEvent.click(link)
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_1' } })
  })

  it('describes a server update phase', async () => {
    const client = feedApi([
      {
        id: 'evt_srv',
        seq: 4199,
        time: '2026-08-14T10:04:00Z',
        workspace_id: workspace.id,
        run_id: '',
        actor_id: alice.id,
        type: 'server.update',
        payload: { phase: 'failed', version: 'v1.3.0', detail: 'checksum mismatch' },
      },
    ])
    seed()
    render(<ActivityRoute params={{}} client={client} />)
    expect(await screen.findByText('Server update to v1.3.0 failed: checksum mismatch')).toBeDefined()
  })

  it('names both runs of an agent message and gives a delivery word only once it is known', async () => {
    const client = feedApi([
      {
        id: 'evt_msg',
        seq: 4199,
        time: '2026-08-14T10:06:00Z',
        workspace_id: workspace.id,
        run_id: 'run_2',
        actor_id: '',
        type: 'coord.message',
        payload: { message_id: 'msg_2', workspace_id: workspace.id, from_run_id: 'run_2', to_run_id: 'run_1', kind: 'question' },
      },
    ])
    seed()
    render(<ActivityRoute params={{}} client={client} />)
    const row = (await screen.findByRole('img', { name: 'Question' })).closest('li') as HTMLElement
    expect(within(row).getByRole('button', { name: 'document the checkout API' })).toBeDefined()
    expect(within(row).getByRole('button', { name: 'rewrite the checkout flow' })).toBeDefined()
    expect(row.textContent).not.toMatch(/Sent|Delivered|Acknowledged/)
    expect(row.textContent).not.toContain('message_id')

    act(() => useStore.setState({ runMessages: { msg_2: message({ id: 'msg_2', kind: 'question', acked_at: '2026-08-14T10:08:00Z' }) } }))
    expect(row.textContent).toContain('Acknowledged')
  })

  it('folds taking and releasing control into one visit row per open', async () => {
    const control = (seq: number, member: string): Event => ({
      id: `evt_c${seq}`, seq, time: `2026-08-14T10:0${seq - 4190}:00Z`, workspace_id: workspace.id, run_id: 'run_1', actor_id: '', type: 'run.controller', payload: { member_id: member },
    })
    seed()
    render(<ActivityRoute params={{}} client={feedApi([control(4191, alice.id), control(4192, ''), control(4193, bob.id), control(4194, bob.id)])} />)
    expect(await screen.findByText(/Bob is viewing the session/)).toBeDefined()
    const rows = within(screen.getByRole('region', { name: 'Activity feed' })).getAllByRole('listitem')
    expect(rows.map((row) => row.textContent?.replace(/^.*ago/, ''))).toEqual([
      expect.stringContaining('Bob is viewing the session'),
      expect.stringContaining('Alice viewed the session'),
    ])
    expect(screen.getByText('2 entries')).toBeDefined()
  })

  it('shows each event type and payload as sent under Raw events', async () => {
    seed()
    render(<ActivityRoute params={{}} client={feedApi()} />)
    await screen.findByText(/waiting on a question/)
    const more = screen.getByRole('button', { name: 'More activity options' })
    fireEvent.pointerDown(more, { button: 0, ctrlKey: false, pointerType: 'mouse' })
    fireEvent.click(await screen.findByRole('menuitemcheckbox', { name: 'Raw events' }))
    expect(await screen.findByText('run.status')).toBeDefined()
    expect(screen.getByText('{"to":"needs-attention","state":"needs-you","reason":"waiting on a question","status_seq":2}')).toBeDefined()
  })

  it('mounts only the rows near the viewport of a long log', async () => {
    const long: Event[] = Array.from({ length: 2000 }, (_, i) => ({
      id: `evt_${i}`,
      seq: head - 2000 + i,
      time: '2026-08-14T10:04:00Z',
      workspace_id: workspace.id,
      run_id: 'run_1',
      actor_id: alice.id,
      type: 'workspace.timeline',
      payload: { kind: 'note', message: `entry ${i}` },
    }))
    seed()
    render(<ActivityRoute params={{}} client={feedApi(long)} />)
    await screen.findByText(/Entry 1999$/)
    const rows = screen.getAllByRole('listitem')
    expect(rows.length).toBeGreaterThan(5)
    expect(rows.length).toBeLessThan(100)
    expect(rows[0].getAttribute('aria-setsize')).toBe('2000')
    expect(rows[0].getAttribute('aria-posinset')).toBe('1')
  })

  it('opens on the active workspace', async () => {
    seed()
    useStore.setState({ workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace }, activeWorkspace: otherWorkspace.id })
    render(<ActivityRoute params={{}} client={feedApi()} />)
    await vi.waitFor(() => expect(useStore.getState().feedFilters.workspaceID).toBe(otherWorkspace.id))
  })

  it('walks the window back without re-reading what it already has', async () => {
    const client = feedApi()
    seed()
    render(<ActivityRoute params={{}} client={client} />)
    await screen.findByText(/waiting on a question/)

    fireEvent.click(screen.getByRole('button', { name: 'Load older' }))

    // The second window starts another 500 back and stops where the first
    // one began, so the newest end is never re-read and never dropped.
    await vi.waitFor(() => expect(windowsAsked(client)).toEqual([head - window, head - 2 * window]))
    await vi.waitFor(() => expect(screen.getAllByRole('listitem')).toHaveLength(3))
    const rows = screen.getAllByRole('listitem')
    expect(rows[0].textContent).toContain('Needs you: waiting on a question')
    expect(rows[2].textContent).toContain('resume')
  })
})

describe('activity filter', () => {
  it('narrows the query to one event type', async () => {
    const client = feedApi()
    seed()
    render(<ActivityRoute params={{}} client={client} />)
    await screen.findByText(/waiting on a question/)
    await openFilter()
    await pickOption(screen.getByLabelText('Show'), 'Session title')
    await vi.waitFor(() => expect(client.workspaceTimeline).toHaveBeenCalledWith(expect.objectContaining({ types: ['run.title'] })))
    expect(screen.getByRole('button', { name: 'Filter, 1 active' })).toBeDefined()
  })

  it('filters branch renames separately from branch moves', async () => {
    const client = feedApi()
    seed()
    render(<ActivityRoute params={{}} client={client} />)
    await screen.findByText(/waiting on a question/)
    await openFilter()
    await pickOption(screen.getByLabelText('Show'), eventLabel['git.branch.renamed'])
    await vi.waitFor(() => expect(client.workspaceTimeline).toHaveBeenCalledWith(
      expect.objectContaining({ types: ['git.branch.renamed'] }),
    ))
  })

  it('narrows the query to one run and one member', async () => {
    const client = feedApi()
    seed()
    render(<ActivityRoute params={{}} client={client} />)
    await screen.findByText(/waiting on a question/)
    await openFilter()
    await pickOption(screen.getByLabelText('Session'), 'rewrite the checkout flow')
    await vi.waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Session')))
    await pickOption(screen.getByLabelText('Member'), bob.display_name)
    await vi.waitFor(() =>
      expect(client.workspaceTimeline).toHaveBeenCalledWith(expect.objectContaining({ run_id: 'run_1', member_id: bob.id })),
    )
  })

  it('clears the run filter when the workspace changes', async () => {
    seed()
    useStore.setState({ workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace } })
    render(<ActivityRoute params={{}} client={feedApi()} />)
    await screen.findByText(/waiting on a question/)
    await openFilter()
    await pickOption(screen.getByLabelText('Session'), 'rewrite the checkout flow')
    await vi.waitFor(() => expect(useStore.getState().feedFilters.runID).toBe('run_1'))
    await vi.waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Session')))
    await pickOption(screen.getByLabelText('Workspace'), otherWorkspace.name)
    await vi.waitFor(() => {
      const f = useStore.getState().feedFilters
      expect(f.workspaceID).toBe(otherWorkspace.id)
      expect(f.runID).toBe('')
    })
  })

  it('offers no workspace choice when there is only one', async () => {
    seed()
    render(<ActivityRoute params={{}} client={feedApi()} />)
    expect((await openFilter()).getAttribute('data-align')).toBe('start')
    expect(screen.queryByLabelText('Workspace')).toBeNull()
    expect(screen.getByLabelText('Show')).toBeDefined()
  })
})

describe('agent message history', () => {
  function mailApi(pages: { messages: RunMessage[]; next_before?: string }[] = [{ messages: mail }]) {
    let page = 0
    return fakeApi({
      ...feedApi(),
      coordMessagesList: vi.fn(async (params: { before?: string }) => {
        page = params.before ? page + 1 : 0
        return pages[page]
      }),
    })
  }

  it('lists the workspace history newest first with sender, recipient and delivery', async () => {
    const client = mailApi()
    seed()
    render(<ActivityRoute params={{}} client={client} />)
    await showMessages()

    await vi.waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(3))
    expect(client.coordMessagesList).toHaveBeenCalledWith(expect.objectContaining({ workspace_id: workspace.id, run_id: undefined }))
    const [reply, question, first] = screen.getAllByRole('article')
    expect(reply.textContent).toContain('Integer cents.')
    expect(reply.textContent).toContain('Acknowledged')
    expect(question.textContent).toContain('Delivered')
    expect(first.textContent).toContain('Sent')
    expect(within(question).getAllByRole('button').map((b) => b.textContent)).toEqual([
      'document the checkout API',
      'rewrite the checkout flow',
      'Thread',
    ])
  })

  it('lays placeholders out in the message row\'s regions, in the same order', async () => {
    seed()
    render(<ActivityRoute params={{}} client={fakeApi({ ...feedApi(), coordMessagesList: vi.fn(() => new Promise<never>(() => {})) })} />)
    await showMessages()
    const placeholder = (await screen.findByRole('status', { name: 'Loading agent messages' }, { timeout: 3000 })).firstElementChild!
    const { container } = render(<MessageRow message={mail[2]} />)
    const row = container.querySelector('article')!

    const classes = (element: Element) => element.className.split(' ')
    const regions = (element: Element) => [element, element.children[1], ...element.children[1].children]
    expect(placeholder.children).toHaveLength(row.children.length)
    expect(regions(placeholder)).toHaveLength(regions(row).length)
    regions(row).forEach((region, i) => expect(classes(regions(placeholder)[i])).toEqual(expect.arrayContaining(classes(region))))
    expect(classes(placeholder.children[2])).toContain('col-start-2')
    expect(classes(row.children[2])).toContain('col-start-2')
  })

  it('searches the loaded bodies', async () => {
    seed()
    render(<ActivityRoute params={{}} client={mailApi()} />)
    await showMessages()
    await vi.waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(3))
    expect(screen.getByRole('searchbox', { name: 'Search agent messages' }).className).toContain('h-7')
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search agent messages' }), { target: { value: 'cents' } })
    await vi.waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(2))
    expect(screen.getByText('2 of 3')).toBeDefined()
  })

  it('opens the messages with an empty search after leaving them', async () => {
    seed()
    render(<ActivityRoute params={{}} client={mailApi()} />)
    const search = () => screen.getByRole<HTMLInputElement>('searchbox', { name: 'Search agent messages' })
    await showMessages()
    fireEvent.change(search(), { target: { value: 'cents' } })
    fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    await pickOption(screen.getByLabelText('Show'), 'Agent messages')
    expect(search().value).toBe('')
    fireEvent.change(search(), { target: { value: 'cents' } })
    fireEvent.click(screen.getByRole('button', { name: 'Remove Agent messages' }))
    await pickOption(screen.getByLabelText('Show'), 'Agent messages')
    expect(search().value).toBe('')
  })

  function threadApi(workspacePage: RunMessage[]) {
    return fakeApi({
      ...feedApi(),
      coordMessagesList: vi.fn(async (params: { correlation_id?: string }) =>
        params.correlation_id
          ? { messages: mail.filter((m) => m.id === params.correlation_id || m.correlation_id === params.correlation_id) }
          : { messages: workspacePage, next_before: workspacePage.length < mail.length ? 'c1' : undefined },
      ),
    })
  }

  it('narrows to one thread from a row', async () => {
    const client = threadApi(mail)
    seed()
    render(<ActivityRoute params={{}} client={client} />)
    await showMessages()
    await vi.waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(3))
    fireEvent.click(within(screen.getAllByRole('article')[1]).getByRole('button', { name: 'Thread' }))
    await vi.waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(2))
    expect(client.coordMessagesList).toHaveBeenCalledWith(expect.objectContaining({ correlation_id: 'msg_2' }))
    expect(screen.getByRole('button', { name: 'Filter, 2 active' })).toBeDefined()
  })

  it('reads the whole thread from the server when part of it is on an older page', async () => {
    const client = threadApi([mail[0]])
    seed()
    render(<ActivityRoute params={{}} client={client} />)
    await showMessages()
    await vi.waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(1))
    fireEvent.click(within(screen.getByRole('article')).getByRole('button', { name: 'Thread' }))
    await vi.waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(2))
    expect(screen.getAllByRole('article')[1].textContent).toContain('Cents or decimals?')
    expect(screen.queryByRole('button', { name: 'Show all' })).toBeNull()
  })

  it('asks the server for one run and keeps only what it sent', async () => {
    const client = mailApi()
    seed()
    render(<ActivityRoute params={{}} client={client} />)
    await showMessages()
    await vi.waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Show')))
    await pickOption(screen.getByLabelText('Sender'), 'document the checkout API')
    await vi.waitFor(() => expect(client.coordMessagesList).toHaveBeenCalledWith(expect.objectContaining({ run_id: 'run_2' })))
    await vi.waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(1))
    expect(screen.getByRole('article').textContent).toContain('Cents or decimals?')
  })

  it('reads every older page on Show all', async () => {
    const client = mailApi([
      { messages: [mail[0]], next_before: 'c1' },
      { messages: [mail[1]], next_before: 'c2' },
      { messages: [mail[2]] },
    ])
    seed()
    render(<ActivityRoute params={{}} client={client} />)
    await showMessages()
    await vi.waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(1))
    fireEvent.click(screen.getByRole('button', { name: 'Show all' }))
    await vi.waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(3))
    expect(vi.mocked(client.coordMessagesList).mock.calls.map(([p]) => p.before)).toEqual([undefined, 'c1', 'c2'])
    expect(screen.queryByRole('button', { name: 'Show all' })).toBeNull()
  })

  it('shows the real error when the history cannot be read', async () => {
    seed()
    const client = fakeApi({
      ...feedApi(),
      coordMessagesList: vi.fn(async () => {
        throw new Error('coord.messages.list: method not found')
      }),
    })
    render(<ActivityRoute params={{}} client={client} />)
    await showMessages()
    expect((await screen.findByRole('alert')).textContent).toContain('method not found')
  })
})

describe('activity reader', () => {
  it('keeps the rows it read last time on screen while it reads them again', async () => {
    seed()
    useStore.setState({ feedFilters: { ...emptyFilters, workspaceID: workspace.id } })
    await openFeed(useStore, feedApi())
    let release!: (page: TimelinePage) => void
    const held = fakeApi({
      workspaceTimeline: vi.fn(async (q: TimelineQuery) =>
        (q.after_seq ?? 0) >= Number.MAX_SAFE_INTEGER
          ? { events: [], next_seq: head, more: false }
          : new Promise<TimelinePage>((resolve) => {
              release = resolve
            })),
    })
    const reading = openFeed(useStore, held)
    await vi.waitFor(() => expect(held.workspaceTimeline).toHaveBeenCalledTimes(2))
    expect(useStore.getState().feed.map((e) => e.seq)).toEqual([4198, 4199])
    release({ events: history, next_seq: head, more: false })
    await reading
    expect(useStore.getState().feed.map((e) => e.seq)).toEqual([4198, 4199])
  })

  it('puts the floor back when a load-older read fails, so a retry fills the gap', async () => {
    const client = feedApi()
    seed()
    useStore.setState({ feedFilters: { ...emptyFilters, workspaceID: workspace.id } })
    await openFeed(useStore, client)
    expect(useStore.getState().feedFloor).toBe(head - window)

    const failing = fakeApi({
      workspaceTimeline: vi.fn(async () => {
        throw new Error('502 Bad Gateway')
      }),
    })
    await olderFeed(useStore, failing)

    // The stretch never loaded, so the floor must not move past it: leaving
    // it advanced would make the next click skip the gap forever.
    expect(useStore.getState().feedOlderError).toContain('502')
    expect(useStore.getState().feedError).toBeNull()
    expect(useStore.getState().feedFloor).toBe(head - window)

    await olderFeed(useStore, client)
    expect(useStore.getState().feedFloor).toBe(head - 2 * window)
    expect(useStore.getState().feed.map((e) => e.seq)).toContain(3400)
  })

  it('reads again on the next event after a failed read, without a reconnect', async () => {
    let fail = true
    const client = fakeApi({
      workspaceTimeline: vi.fn(async (q: TimelineQuery) => {
        if (fail) throw new Error('502 Bad Gateway')
        const after = q.after_seq ?? 0
        if (after >= Number.MAX_SAFE_INTEGER) return { events: [], next_seq: head, more: false }
        return { events: history, next_seq: head, more: false }
      }),
    })
    seed()
    render(<ActivityRoute params={{}} client={client} />)
    expect((await screen.findByRole('alert')).textContent).toContain('502')

    fail = false
    useStore.setState({ lastSeq: 1 })

    expect(await screen.findByText(/waiting on a question/)).toBeDefined()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(windowsAsked(client)).toEqual([head - window])
  })

  it('reads on from the cursor when a later read stopped short', async () => {
    const client = feedApi()
    seed()
    render(<ActivityRoute params={{}} client={client} />)
    expect(await screen.findByText(/waiting on a question/)).toBeDefined()
    act(() => useStore.setState({ feedTruncated: true }))

    act(() => useStore.setState({ lastSeq: 1 }))

    await vi.waitFor(() => expect(windowsAsked(client)).toEqual([head - window, head]))
    await vi.waitFor(() => expect(useStore.getState().feedTruncated).toBe(false))
  })

  // A log that grows from `head` while reads fail: probes answer its head,
  // forward pages walk it 200 at a time, and Load older finds `olderHistory`.
  function growingLogApi() {
    const log = { head, failProbe: false, failPage: false }
    const client = fakeApi({
      workspaceTimeline: vi.fn(async (q: TimelineQuery) => {
        const after = q.after_seq ?? 0
        if (after >= Number.MAX_SAFE_INTEGER) {
          if (log.failProbe) throw new Error('502 Bad Gateway')
          return { events: [], next_seq: log.head, more: false }
        }
        if (log.failPage) throw new Error('connection reset')
        if (after < head - window) return { events: olderHistory, next_seq: head - window, more: false }
        const next = Math.min(after + 200, log.head)
        return { events: [], next_seq: next, more: next < log.head }
      }),
    })
    return { client, log }
  }

  function reconnect() {
    act(() => useStore.setState({ connection: 'offline' }))
    act(() => useStore.setState({ connection: 'live' }))
  }

  function openActivity(client: Api) {
    seed()
    useStore.setState({ connection: 'live' })
    render(<ActivityRoute params={{}} client={client} />)
  }

  async function showType(label: string) {
    if (!screen.queryByRole('dialog')) await openFilter()
    await pickOption(screen.getByLabelText('Show'), label)
  }

  it('reads the new filter\'s window when a live event lands after its probe failed', async () => {
    const { client, log } = growingLogApi()
    openActivity(client)
    await vi.waitFor(() => expect(useStore.getState().feedCursor).toBe(head))

    log.failProbe = true
    await showType('Session state')
    expect((await screen.findByRole('alert')).textContent).toContain('502')
    log.failProbe = false

    const before = windowsAsked(client).length
    act(() => {
      useStore.getState().appendLiveEvent({ ...history[1], id: 'evt_live', seq: head + 5 })
      useStore.setState({ lastSeq: head + 5 })
    })

    await vi.waitFor(() => expect(windowsAsked(client).length).toBeGreaterThan(before))
    expect(windowsAsked(client)[before]).toBe(head - window)
  })

  it('reads the head again on reconnect when a return to an empty filter failed its probe', async () => {
    const { client, log } = growingLogApi()
    openActivity(client)
    await vi.waitFor(() => expect(useStore.getState().feedCursor).toBe(head))
    await showType('Session state')
    await vi.waitFor(() => expect(useStore.getState().feedLoading).toBe(false))
    expect(useStore.getState().feed).toHaveLength(0)

    log.head = head + 1200
    log.failProbe = true
    await showType('Every event')
    expect((await screen.findByRole('alert')).textContent).toContain('502')
    log.failProbe = false

    const before = windowsAsked(client).length
    reconnect()

    await vi.waitFor(() => expect(useStore.getState().feedCursor).toBe(log.head))
    expect(windowsAsked(client)[before]).toBe(log.head - window)
    expect(useStore.getState().feedTruncated).toBe(false)
  })

  it('reads the head again on reconnect when the first page after a good probe failed', async () => {
    const { client, log } = growingLogApi()
    log.failPage = true
    openActivity(client)
    expect((await screen.findByRole('alert')).textContent).toContain('connection reset')
    log.failPage = false

    log.head = head + 1200
    const before = windowsAsked(client).length
    reconnect()

    await vi.waitFor(() => expect(useStore.getState().feedCursor).toBe(log.head))
    expect(windowsAsked(client)[before]).toBe(log.head - window)
    expect(useStore.getState().feedTruncated).toBe(false)
  })

  it('offers Load older only once a forward page landed, so a reconnect reads the head again', async () => {
    const { client, log } = growingLogApi()
    log.failPage = true
    openActivity(client)
    expect((await screen.findByRole('alert')).textContent).toContain('connection reset')
    log.failPage = false

    const older = screen.getByRole('button', { name: 'Load older' })
    expect(older).toHaveProperty('disabled', true)
    fireEvent.click(older)

    log.head = head + 1200
    const before = windowsAsked(client).length
    reconnect()

    await vi.waitFor(() => expect(useStore.getState().feedCursor).toBe(log.head))
    expect(windowsAsked(client)[before]).toBe(log.head - window)
    expect(useStore.getState().feed.map((e) => e.seq)).not.toContain(3400)
  })

  it('reads the window under a live event when the first page failed and Load older was clicked', async () => {
    const { client, log } = growingLogApi()
    log.failPage = true
    openActivity(client)
    expect((await screen.findByRole('alert')).textContent).toContain('connection reset')
    log.failPage = false

    fireEvent.click(screen.getByRole('button', { name: 'Load older' }))
    log.head = head + 1
    act(() => {
      useStore.getState().appendLiveEvent({ ...history[1], id: 'evt_live', seq: log.head })
      useStore.setState({ lastSeq: log.head })
    })

    await vi.waitFor(() => expect(windowsAsked(client)).toContain(log.head - window))
    await vi.waitFor(() => expect(useStore.getState().feedLoading).toBe(false))
    expect(useStore.getState().feedCursor).toBe(log.head)
  })

  it('offers no Load older from a floor whose probe failed', async () => {
    const { client, log } = growingLogApi()
    openActivity(client)
    await vi.waitFor(() => expect(useStore.getState().feedCursor).toBe(head))

    log.failProbe = true
    await showType('Session state')
    expect((await screen.findByRole('alert')).textContent).toContain('502')
    log.failProbe = false

    const before = windowsAsked(client).length
    const older = screen.getByRole('button', { name: 'Load older' })
    expect(older).toHaveProperty('disabled', true)
    fireEvent.click(older)
    expect(windowsAsked(client)).toHaveLength(before)
  })

  it('keeps rows Load older showed and reads on from the head on reconnect', async () => {
    const { client, log } = growingLogApi()
    openActivity(client)
    await vi.waitFor(() => expect(useStore.getState().feedCursor).toBe(head))

    fireEvent.click(screen.getByRole('button', { name: 'Load older' }))
    await vi.waitFor(() => expect(useStore.getState().feed.map((e) => e.seq)).toEqual([3400]))

    log.head = head + 200
    const before = windowsAsked(client).length
    reconnect()

    await vi.waitFor(() => expect(useStore.getState().feedCursor).toBe(log.head))
    expect(windowsAsked(client)[before]).toBe(head)
    expect(useStore.getState().feed.map((e) => e.seq)).toEqual([3400])
  })

  it('reads again from Retry after a failed first read', async () => {
    let fail = true
    const client = fakeApi({
      workspaceTimeline: vi.fn(async (q: TimelineQuery) => {
        if (fail) throw new Error('502 Bad Gateway')
        if ((q.after_seq ?? 0) >= Number.MAX_SAFE_INTEGER) return { events: [], next_seq: head, more: false }
        return { events: history, next_seq: head, more: false }
      }),
    })
    openActivity(client)
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('502 Bad Gateway')

    fail = false
    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))

    expect(await screen.findByText(/waiting on a question/)).toBeDefined()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(windowsAsked(client)).toEqual([head - window])
  })

  it('keeps a failed forward read standing through Load older, so Retry still reads the gap', async () => {
    const floor = head - window
    const firstRow = { ...history[0], seq: floor + 100 }
    const gapRow = { ...history[1], id: 'evt_gap', seq: floor + 300 }
    let failGap = true
    let releaseOlder = () => {}
    const olderAnswered = new Promise<void>((resolve) => {
      releaseOlder = resolve
    })
    const client = fakeApi({
      workspaceTimeline: vi.fn(async (q: TimelineQuery) => {
        const after = q.after_seq ?? 0
        if (after >= Number.MAX_SAFE_INTEGER) return { events: [], next_seq: head, more: false }
        if (after < floor) {
          await olderAnswered
          return { events: olderHistory, next_seq: floor, more: true }
        }
        if (after === floor) return { events: [firstRow], next_seq: floor + 200, more: true }
        if (failGap) throw new Error('connection reset')
        return { events: [gapRow], next_seq: head, more: false }
      }),
    })
    openActivity(client)
    expect((await screen.findByRole('alert')).textContent).toContain('connection reset')

    fireEvent.click(screen.getByRole('button', { name: 'Load older' }))
    const alert = screen.getByRole('alert')
    expect(alert.textContent).toContain('connection reset')
    expect(within(alert).getByRole('button', { name: 'Retry' })).toHaveProperty('disabled', true)

    await act(async () => releaseOlder())
    await vi.waitFor(() => expect(useStore.getState().feedLoading).toBe(false))
    expect(useStore.getState().feed.map((e) => e.seq)).toContain(3400)
    expect(screen.getByRole('alert').textContent).toContain('connection reset')

    // A live event must not carry the cursor past the unread stretch.
    act(() => useStore.getState().appendLiveEvent({ ...history[1], id: 'evt_live', seq: head + 5 }))
    expect(useStore.getState().feedCursor).toBe(floor + 200)

    failGap = false
    fireEvent.click(within(screen.getByRole('alert')).getByRole('button', { name: 'Retry' }))

    await vi.waitFor(() => expect(useStore.getState().feed.map((e) => e.seq)).toEqual([3400, floor + 100, floor + 300, head + 5]))
    expect(screen.queryByRole('alert')).toBeNull()
    expect(windowsAsked(client).at(-1)).toBe(floor + 200)
  })

  it('keeps a cut-short forward read standing through Load older', async () => {
    const floor = head - window
    const client = fakeApi({
      workspaceTimeline: vi.fn(async (q: TimelineQuery) => {
        const after = q.after_seq ?? 0
        if (after >= Number.MAX_SAFE_INTEGER) return { events: [], next_seq: head, more: false }
        if (after < floor) return { events: olderHistory, next_seq: floor, more: true }
        return { events: [], next_seq: after + 200, more: true }
      }),
    })
    seed()
    useStore.setState({ feedFilters: { ...emptyFilters, workspaceID: workspace.id }, feedViews: 1 })
    await openFeed(useStore, client)
    const cursor = useStore.getState().feedCursor
    expect(useStore.getState().feedTruncated).toBe(true)

    await olderFeed(useStore, client)
    expect(useStore.getState().feed.map((e) => e.seq)).toEqual([3400])
    expect(useStore.getState().feedTruncated).toBe(true)

    useStore.getState().appendLiveEvent({ ...history[1], id: 'evt_live', seq: cursor + 5000 })
    expect(useStore.getState().feedCursor).toBe(cursor)
  })

  // The window opens at `floor`: its first page lands, the next forward page
  // fails while `failGap`, and Load older walks back 500 at a time, stopping
  // at the previous floor unless `olderToHead` makes it a sparse read that
  // runs through to the head.
  function splitLogApi() {
    const floor = head - window
    const rows = { first: { ...history[0], seq: floor + 100 }, gap: { ...history[1], id: 'evt_gap', seq: floor + 300 } }
    const log = { failGap: true, failOlder: false, olderToHead: false }
    const client = fakeApi({
      workspaceTimeline: vi.fn(async (q: TimelineQuery) => {
        const after = q.after_seq ?? 0
        if (after >= Number.MAX_SAFE_INTEGER) return { events: [], next_seq: head, more: false }
        if (after < floor) {
          if (log.failOlder) throw new Error('503 Service Unavailable')
          const older = after < 3400 ? olderHistory : []
          if (log.olderToHead) return { events: [...older, rows.first, rows.gap], next_seq: head, more: false }
          return { events: older, next_seq: after + window, more: true }
        }
        if (after === floor) return { events: [rows.first], next_seq: floor + 200, more: true }
        if (log.failGap) throw new Error('502 Bad Gateway')
        return { events: [rows.gap], next_seq: head, more: false }
      }),
    })
    return { client, log, floor }
  }

  it('retries a failed Load older from Retry when the forward read reached the head', async () => {
    const { client, log, floor } = splitLogApi()
    log.failGap = false
    openActivity(client)
    await vi.waitFor(() => expect(useStore.getState().feedCursor).toBe(head))

    log.failOlder = true
    fireEvent.click(screen.getByRole('button', { name: 'Load older' }))
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('Load older failed: 503 Service Unavailable')

    log.failOlder = false
    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))

    await vi.waitFor(() => expect(useStore.getState().feed.map((e) => e.seq)).toContain(3400))
    expect(screen.queryByRole('alert')).toBeNull()
    expect(windowsAsked(client).at(-1)).toBe(floor - window)
  })

  it('keeps the forward failure apart from Load older\'s and retries the forward read first', async () => {
    const { client, log, floor } = splitLogApi()
    openActivity(client)
    expect((await screen.findByRole('alert')).textContent).toContain('502 Bad Gateway')

    log.failOlder = true
    fireEvent.click(screen.getByRole('button', { name: 'Load older' }))
    await screen.findByText(/Load older failed: 503/)
    expect(screen.getByRole('alert').textContent).toContain('502 Bad Gateway')

    log.failOlder = false
    fireEvent.click(screen.getByRole('button', { name: 'Load older' }))
    await vi.waitFor(() => expect(screen.queryByText(/Load older failed/)).toBeNull())
    expect(screen.getByRole('alert').textContent).toContain('502 Bad Gateway')
    expect(useStore.getState().feed.map((e) => e.seq)).toContain(3400)
    act(() => useStore.getState().appendLiveEvent({ ...history[1], id: 'evt_live', seq: head + 5 }))
    expect(useStore.getState().feedCursor).toBe(floor + 200)

    log.failOlder = true
    fireEvent.click(screen.getByRole('button', { name: 'Load older' }))
    await screen.findByText(/Load older failed: 503/)
    log.failOlder = false
    log.failGap = false

    fireEvent.click(within(screen.getByRole('alert')).getByRole('button', { name: 'Retry' }))
    await vi.waitFor(() => expect(screen.getByRole('alert').textContent).not.toContain('502'))
    expect(screen.getByRole('alert').textContent).toContain('Load older failed: 503')
    expect(windowsAsked(client).at(-1)).toBe(floor + 200)
    expect(useStore.getState().feedCursor).toBe(head)

    fireEvent.click(within(screen.getByRole('alert')).getByRole('button', { name: 'Retry' }))
    await vi.waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(windowsAsked(client).at(-1)).toBe(floor - 2 * window)
    expect(useStore.getState().feed.map((e) => e.seq)).toEqual([3400, floor + 100, floor + 300, head + 5])
  })

  it('clears the forward failure when a sparse Load older read runs through to the head', async () => {
    const { client, log } = splitLogApi()
    openActivity(client)
    expect((await screen.findByRole('alert')).textContent).toContain('502 Bad Gateway')

    log.olderToHead = true
    fireEvent.click(screen.getByRole('button', { name: 'Load older' }))

    await vi.waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(useStore.getState().feedCursor).toBe(head)
    expect(useStore.getState().feed.map((e) => e.seq)).toContain(head - window + 300)
    act(() => useStore.getState().appendLiveEvent({ ...history[1], id: 'evt_live', seq: head + 5 }))
    expect(useStore.getState().feedCursor).toBe(head + 5)
  })

  it('abandons a read the view has already moved on from', async () => {
    let release = (_: TimelinePage) => {}
    const inFlight = new Promise<TimelinePage>((resolve) => {
      release = resolve
    })
    const client = fakeApi({
      workspaceTimeline: vi.fn(async (q: TimelineQuery) =>
        (q.after_seq ?? 0) >= Number.MAX_SAFE_INTEGER ? { events: [], next_seq: head, more: false } : inFlight,
      ),
    })
    seed()
    useStore.setState({ feedFilters: { ...emptyFilters, workspaceID: workspace.id } })

    const reading = openFeed(useStore, client)
    await vi.waitFor(() => expect(useStore.getState().feedFloor).toBe(head - window))

    // A filter change makes the in-flight page stale: it must write nothing,
    // not even the loading flag the new read owns.
    useStore.getState().beginFeed()
    release({ events: history, next_seq: head, more: false })
    await reading

    expect(useStore.getState().feed).toHaveLength(0)
    expect(useStore.getState().feedLoading).toBe(true)
  })
})

describe('raw events', () => {
  it('shows the read error and no empty-state line when the opening probe fails', async () => {
    const client = feedApi()
    seed()
    useStore.setState({ feedFilters: { ...emptyFilters, workspaceID: workspace.id } })
    await openFeed(useStore, client)
    expect(useStore.getState().feed.length).toBeGreaterThan(0)

    const failing = fakeApi({
      workspaceTimeline: vi.fn(async () => {
        throw new Error('502 Bad Gateway')
      }),
    })
    render(<RawEventsDialog run={toRecord(run({ id: 'run_2' }))} open onOpenChange={() => {}} returnTo={null} client={failing} />)

    expect(await screen.findByText(/502 Bad Gateway/)).toBeTruthy()
    expect(screen.queryByText('Nothing recorded for this session yet.')).toBeNull()
    expect(screen.getByRole('button', { name: 'Load older' })).toHaveProperty('disabled', true)
  })
})
