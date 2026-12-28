import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { api } from '@/lib/api'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { composerDraft } from '@/routes/run/composer-state'
import type { RunNavigation } from '@/routes/run/header'
import type { RunRoom } from '@/routes/run/room'
import { flattenRows, TimelineRow, useRowContext, type RowContext } from '@/routes/run/session-rows'
import { useStore } from '@/store'
import type { SessionRow } from '@/store/session-rows'
import { alice, bob, roomMessage, run, serverInfo } from '@/test/fixtures'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

it('shows a held mail wake as an event that the member in control types now or dismisses', () => {
  useStore.setState({ info: serverInfo, members: { [alice.id]: alice }, roomActionError: {} })
  const decide = vi.fn(async () => {})
  const ctx: RowContext = { runID: 'run_1', task: 'task', ownerID: alice.id, hasAgentTerminal: true, openTerminal: () => {}, reveal: () => {}, steer: { decide } }
  const wake: SessionRow = {
    kind: 'user', id: 'wake_1', at: '2026-08-14T10:00:00Z', body: '1 unread message from another agent. Cloudfield will type a line telling the agent to read its inbox.',
    authorID: alice.id, via: 'agent mail', delivery: 'Queued', deliverAfter: '2099-01-01T00:00:00Z',
  }
  const { container, rerender } = render(<TimelineRow item={{ kind: 'row', key: wake.id, row: wake, open: false }} ctx={ctx} />)
  expect(container.querySelector('[data-slot=message-row]')).toBeNull()
  expect(screen.getByText(/^Agent mail \/ Types in \d+s$/)).toBeDefined()
  expect(screen.getByText(wake.body)).toBeDefined()
  expect(screen.getByRole('button', { name: 'Dismiss' })).toBeDefined()
  fireEvent.click(screen.getByRole('button', { name: 'Type it now' }))
  expect(decide).toHaveBeenCalledWith('wake_1', true)

  const refusal = 'the line was not typed and stays queued: scheduler: typed wake held: the terminal may have text that was not sent; send it with Enter and the line is typed after that'
  act(() => useStore.getState().setRoomActionError(wake.id, refusal))
  expect(screen.getByRole('alert').textContent).toBe(refusal)

  const takeControl = vi.fn()
  rerender(<TimelineRow item={{ kind: 'row', key: wake.id, row: { ...wake, deliverAfter: '2026-08-14T10:00:45Z' }, open: false }} ctx={{ ...ctx, steer: { takeControl } }} />)
  expect(screen.getByText('Agent mail / Waiting')).toBeDefined()
  fireEvent.click(screen.getByRole('button', { name: 'Take control to decide' }))
  expect(takeControl).toHaveBeenCalled()

  rerender(<TimelineRow item={{ kind: 'row', key: wake.id, row: { ...wake, delivery: 'Denied', deliverAfter: undefined }, open: false }} ctx={ctx} />)
  expect(screen.getByText('Agent mail / Dismissed')).toBeDefined()
  expect(screen.queryByText(wake.body)).toBeNull()
  expect(screen.queryByRole('button')).toBeNull()
})

it.each([
  ['Queued', undefined],
  ['Queued for the agent', [{ member_id: bob.id, start: 0, length: 3 }]],
])('marks a message queued behind the turn "%s" by whether it mentions someone, who is told already', (word, mentions) => {
  useStore.setState({ info: serverInfo, members: { [alice.id]: alice, [bob.id]: bob }, roomActionError: {}, roomMessages: {} })
  const ctx: RowContext = { runID: 'run_1', task: 'task', ownerID: alice.id, hasAgentTerminal: true, openTerminal: () => {}, reveal: () => {} }
  const sent: SessionRow = { kind: 'user', id: 'q', at: '2026-08-14T10:00:00Z', body: 'Bob look', mentions, authorID: alice.id, delivery: 'Queued' }
  render(<TimelineRow item={{ kind: 'row', key: sent.id, row: sent, open: false }} ctx={ctx} />)
  expect(screen.getByText(/^Queued/).textContent).toBe(word)
})

it('names your own Assistant, not you, with Your and the Assistant badge', () => {
  useStore.setState({ info: serverInfo, members: { [alice.id]: alice } })
  const ctx: RowContext = { runID: 'run_1', task: 'task', ownerID: alice.id, hasAgentTerminal: true, openTerminal: () => {}, reveal: () => {} }
  const sent: SessionRow = { kind: 'user', id: 'own', at: '2026-08-14T10:00:00Z', body: 'rebase first', authorID: alice.id, via: 'the Assistant' }
  render(<TimelineRow item={{ kind: 'row', key: sent.id, row: sent, open: false }} ctx={ctx} />)
  expect(screen.getByText('Your')).toBeDefined()
  expect(screen.queryByText(/Alice/)).toBeNull()
  expect(screen.getByText('Assistant', { selector: '[data-slot=badge]' }).getAttribute('aria-hidden')).toBeNull()
  expect(screen.queryByText(/'s Assistant/)).toBeNull()
})

it('puts the Assistant badge beside a teammate whose assistant sent a message, and a connector label beside one a connector sent', () => {
  useStore.setState({ info: serverInfo, members: { [alice.id]: alice, [bob.id]: bob }, roomActionError: {}, roomMessages: {} })
  const ctx: RowContext = { runID: 'run_1', task: 'task', ownerID: alice.id, hasAgentTerminal: true, openTerminal: () => {}, reveal: () => {} }
  const alike = `the ${String.fromCharCode(0x410)}ssistant`
  const row = (id: string, via: string): SessionRow => ({ kind: 'user', id, at: '2026-08-14T10:00:00Z', body: `from ${id}`, authorID: bob.id, via, delivery: 'Sent' })
  const { rerender } = render(<TimelineRow item={{ kind: 'row', key: 'a', row: row('a', 'the Assistant'), open: false }} ctx={ctx} />)
  expect(screen.getByText('Bob')).toBeDefined()
  expect(screen.getByText('Assistant', { selector: '[data-slot=badge]' })).toBeDefined()
  expect(screen.getByText("'s Assistant").className).toContain('sr-only')
  rerender(<TimelineRow item={{ kind: 'row', key: 'c', row: row('c', alike), open: false }} ctx={ctx} />)
  const label = screen.getByText(`(${alike} connector)`)
  expect(label.className).toMatch(/\bmin-w-0\b.*\btruncate\b/)
  const sender = screen.getByText('Bob')
  expect(sender.className.split(' ')).toEqual(expect.arrayContaining(['shrink-0', 'max-w-full']))
  expect(sender.className.split(' ')).not.toContain('min-w-0')
  expect(screen.queryByText('Assistant', { selector: '[data-slot=badge]' })).toBeNull()
})

it('marks a reply an assistant posted under a teammate question', () => {
  useStore.setState({ info: serverInfo, members: { [alice.id]: alice, [bob.id]: bob } })
  const ctx: RowContext = { runID: 'run_1', task: 'task', ownerID: alice.id, hasAgentTerminal: true, openTerminal: () => {}, reveal: () => {} }
  const asked: SessionRow = { kind: 'request', id: 'q1', at: '2026-08-14T10:00:00Z', answer: 'reply', authorID: bob.id, via: 'ChatGPT', title: 'Bob asked', body: 'which port?', reply: { id: 'r1', authorID: alice.id, via: 'the Assistant', body: '8080' } }
  const { container } = render(<TimelineRow item={{ kind: 'row', key: asked.id, row: asked, open: false }} ctx={ctx} />)
  expect(container.textContent?.replace(/\s+/g, ' ')).toContain("Bob (ChatGPT connector) asked: which port? / Alice's Assistant Assistant replied: 8080")
  expect(screen.getByText('Assistant', { selector: '[data-slot=badge]' })).toBeDefined()
})

it('shows why a teammate message was not approved or denied on its row', () => {
  useStore.setState({ info: serverInfo, members: { [alice.id]: alice, [bob.id]: bob }, roomActionError: {} })
  const ctx: RowContext = { runID: 'run_1', task: 'task', ownerID: alice.id, hasAgentTerminal: true, openTerminal: () => {}, reveal: () => {}, steer: { decide: vi.fn(async () => {}) } }
  const held: SessionRow = { kind: 'user', id: 'steer_1', at: '2026-08-14T10:00:00Z', body: 'add a test', authorID: bob.id, delivery: 'Queued', deliverAfter: '2099-01-01T00:00:00Z' }
  render(<TimelineRow item={{ kind: 'row', key: held.id, row: held, open: false }} ctx={ctx} />)
  expect(screen.getByRole('button', { name: 'Approve' })).toBeDefined()
  expect(screen.queryByRole('alert')).toBeNull()
  act(() => useStore.getState().setRoomActionError(held.id, 'room message already resolved with a different outcome'))
  expect(screen.getByRole('alert').textContent).toBe('room message already resolved with a different outcome')
})

it('says a message held for a Standard session whose agent is not running sends when the agent runs again, with nothing to approve', () => {
  const held = roomMessage({ id: 'held', kind: 'steer_request', state: 'sent', agent_delivery: 'queued', actor_id: alice.id, body: 'rebase first' })
  useStore.setState({ info: serverInfo, members: { [alice.id]: alice }, roomActionError: {}, roomMessages: { run_1: [held] } })
  useStore.getState().upsertRun(run({ id: 'run_1', mode: 'tui', status: 'needs-attention', state: 'waiting', conversation_error: 'the agent exited with code 0' }))
  const ctx: RowContext = { runID: 'run_1', task: 'task', ownerID: alice.id, hasAgentTerminal: true, openTerminal: () => {}, reveal: () => {}, steer: { decide: vi.fn(async () => {}) } }
  const row: SessionRow = { kind: 'user', id: 'held', at: '2026-08-14T10:00:00Z', body: 'rebase first', authorID: alice.id, delivery: 'Queued' }
  render(<TimelineRow item={{ kind: 'row', key: row.id, row, open: false }} ctx={ctx} />)
  expect(screen.getByText('Sends when the agent runs again')).toBeDefined()
  expect(screen.queryByRole('button', { name: /Approve|Deliver now|decide/ })).toBeNull()
  act(() => useStore.getState().patchRun('run_1', { conversation_error: undefined }))
  expect(screen.queryByText('Sends when the agent runs again')).toBeNull()
})

describe('a message the server holds for the agent', () => {
  const agent = { hasAgentTerminal: true, localControl: false, steerable: false, controlUnavailable: true, session: { takeControl: vi.fn() } } as unknown as AgentTerminal
  const held = roomMessage({ id: 'held', kind: 'steer_request', state: 'sent', agent_delivery: 'queued', cause: 'sandbox', actor_id: alice.id, body: 'rebase first' })
  const row: SessionRow = { kind: 'user', id: 'held', at: '2026-08-14T10:00:00Z', body: 'rebase first', authorID: alice.id, delivery: 'Waits for the sandbox', cause: 'sandbox' }

  function Held({ row: shown = row, focusComposer = () => {} }: { row?: SessionRow; focusComposer?: () => void }) {
    const record = useStore((s) => s.runs.run_1!)
    const nav: RunNavigation = { go: () => {}, reveal: () => {}, focusComposer, focusRequest: () => {} }
    const ctx = useRowContext(record, agent, nav, {} as RunRoom)
    return <TimelineRow item={{ kind: 'row', key: shown.id, row: shown, open: false }} ctx={ctx} />
  }

  function seed(message = held) {
    useStore.setState({ info: serverInfo, capabilities: { gateway: 'remote', methods: ['*'], ws: [] }, members: { [alice.id]: alice, [bob.id]: bob }, roomActionError: {}, roomMessages: { run_1: [message] } })
    useStore.getState().upsertRun(run({ id: 'run_1', status: 'needs-attention', sandbox: { state: 'none', released_at: '2026-08-14T10:30:00Z' } }))
  }

  it('goes back into your message box when you take it back', async () => {
    seed()
    vi.mocked(api.runRoomTakeBack).mockResolvedValue({ ...held, state: 'cancelled' })
    const focusComposer = vi.fn()
    render(<Held focusComposer={focusComposer} />)

    fireEvent.click(screen.getByRole('button', { name: 'Take back' }))

    await waitFor(() => expect(composerDraft('run_1').body).toBe('rebase first'))
    expect(api.runRoomTakeBack).toHaveBeenCalledWith('held')
    expect(focusComposer).toHaveBeenCalled()
    expect(useStore.getState().roomMessages.run_1![0]!.state).toBe('cancelled')
    expect(screen.queryByRole('button', { name: 'Take back' })).toBeNull()
  })

  it('keeps the message and shows the refusal when the server will not give it back', async () => {
    seed()
    vi.mocked(api.runRoomTakeBack).mockRejectedValue(new Error('run.room.take_back: the message is no longer waiting'))
    render(<Held />)

    fireEvent.click(screen.getByRole('button', { name: 'Take back' }))

    expect((await screen.findByRole('alert')).textContent).toBe('the message is no longer waiting')
    expect(screen.getByRole('button', { name: 'Take back' })).toHaveProperty('disabled', false)
  })

  it('keeps a message of yours that starts like the report reminder, with its Take back', () => {
    const body = 'Report your state with cloudfield_report or cloudfield-internal report before you finish.'
    seed({ ...held, body })
    render(<Held row={{ ...row, body }} />)
    expect(screen.getByText(body)).toBeDefined()
    expect(screen.getByRole('button', { name: 'Take back' })).toBeDefined()
  })

  it.each([
    ['a teammate’s message', { ...held, actor_id: bob.id }, { ...row, authorID: bob.id }],
    ['a message queued behind a turn, with no cause', { ...held, cause: undefined }, { ...row, cause: undefined, delivery: 'Queued' as const }],
  ])('offers no Take back on %s', (_, message, shown) => {
    seed(message)
    render(<Held row={shown} />)
    expect(screen.queryByRole('button', { name: 'Take back' })).toBeNull()
  })
})

it('names the agent once per turn, on its first row after a message or an outcome', () => {
  const at = '2026-08-14T10:00:00Z'
  const finished = { kind: 'finished' as const, id: 'end:1', at, text: 'Finished in 38s', tone: 'done' as const }
  const rows: SessionRow[] = [
    { kind: 'user', id: 'u1', at, body: 'go' },
    { kind: 'assistant', id: 'a1', at, text: 'Looking.', streaming: false },
    { kind: 'event', id: 'e1', at, text: 'Mode set to plan' },
    { kind: 'assistant', id: 'a2', at, text: 'Done.', streaming: false, outcome: finished },
    { kind: 'assistant', id: 'a3', at, text: 'Woken.', streaming: false },
  ]
  expect(flattenRows(rows, undefined).map((item) => item.kind === 'row' && item.author === true)).toEqual([false, true, false, false, true])
})

it('opens a turn under the agent and closes it with its outcome, Copy and Open in Trace', () => {
  const at = '2026-08-14T10:00:00Z'
  const openTrace = vi.fn()
  const ctx: RowContext = { runID: 'run_1', task: 'task', ownerID: alice.id, hasAgentTerminal: false, openTerminal: () => {}, reveal: () => {}, author: { agent: 'claude', name: 'Claude Code' }, openTrace }
  const [item] = flattenRows([{ kind: 'assistant', id: 'a', at, text: 'Done.', streaming: false, outcome: { kind: 'finished', id: 'end:1', at, text: 'Finished in 38s', tone: 'done' } }], undefined)
  render(<TimelineRow item={item!} ctx={ctx} />)
  expect(screen.getByText('Claude Code')).toBeDefined()
  expect(screen.getByText('Finished in 38s')).toBeDefined()
  expect(screen.getByRole('button', { name: 'Copy' })).toBeDefined()
  fireEvent.click(screen.getByRole('button', { name: 'Open in Trace' }))
  expect(openTrace).toHaveBeenCalledOnce()
})

describe('what a turn shows in full', () => {
  const at = '2026-08-14T10:00:00Z'
  const ctx: RowContext = { runID: 'run_1', task: 'task', ownerID: alice.id, hasAgentTerminal: false, openTerminal: () => {}, reveal: () => {} }

  it('wraps a failed session\'s reason instead of cutting it', () => {
    const text = 'Interrupted: Ended by a server restart with unmerged work on cloudfield/run-ended-1 / open it to continue from the branch'
    render(<TimelineRow item={{ kind: 'row', key: 'end', row: { kind: 'finished', id: 'end', at, text, tone: 'failed' }, open: false }} ctx={ctx} />)
    const reason = screen.getByText(text)
    expect(reason.parentElement!.className.split(' ')).toContain('break-words')
    expect(reason.parentElement!.className.split(' ')).not.toContain('truncate')
  })

  it('wraps the whole command an opened step ran', () => {
    const command = "cd /workspace && go test ./internal/... -run TestFoo -count=1 2>&1 | tail -50"
    const entry = { id: 't', tool: 'execute', label: `Ran ${command}`, status: 'done' as const, at, command, output: 'ok\n', exitCode: 0 }
    render(<TimelineRow item={{ kind: 'detail', key: 'd', entry }} ctx={ctx} />)
    const head = screen.getByText(command).closest('code')!
    expect(head.className.split(' ')).toEqual(expect.arrayContaining(['break-all', 'whitespace-pre-wrap']))
    expect(head.className.split(' ')).not.toContain('truncate')
  })

  it('sets the edited file in code font', () => {
    const entry = { id: 'e', tool: 'edit', label: 'Edited src/billing.js', status: 'done' as const, at, diffs: [{ path: 'src/billing.js', patch: '-a\n+b' }] }
    render(<TimelineRow item={{ kind: 'step', key: 's', step: { kind: 'tool', id: 'e', at, entry }, live: false }} ctx={ctx} />)
    expect(screen.getByText('src/billing.js').className.split(' ')).toContain('font-code')
    expect(screen.getByRole('button', { name: /^Edited src\/billing\.js/ })).toBeDefined()
  })

  it('draws no empty bubble over a message that is only files', () => {
    useStore.setState({ info: serverInfo, members: { [alice.id]: alice } })
    const { container } = render(<TimelineRow item={{ kind: 'row', key: 'u', row: { kind: 'user', id: 'u', at, body: '', files: ['/workspace/notes.txt'] }, open: false }} ctx={ctx} />)
    expect(container.querySelector('[data-slot=message-row]')!.firstElementChild!.getAttribute('aria-label')).toBe('Attachments')
    expect(screen.getByText('notes.txt')).toBeDefined()
  })

  it('shows Cloudfield\'s report reminder as its own quiet note, with its text behind Show', () => {
    useStore.setState({ info: serverInfo, members: { [alice.id]: alice }, expandedRows: {} })
    const body = 'Report your state with cloudfield_report or cloudfield-internal report (answered, waiting) before ending the turn.'
    const { container } = render(<TimelineRow item={{ kind: 'row', key: 'r', row: { kind: 'user', id: 'r', at, body }, open: false }} ctx={ctx} />)
    expect(container.querySelector('[data-slot=message-row]')).toBeNull()
    expect(screen.queryByText(body)).toBeNull()
    const note = screen.getByRole('button', { name: /^Cloudfield reminded the agent to report its state/ })
    expect(note.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(note)
    expect(note.getAttribute('aria-expanded')).toBe('true')
    expect(screen.getByText(body)).toBeDefined()
  })
})
