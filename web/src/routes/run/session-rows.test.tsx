import { act, fireEvent, render, screen } from '@testing-library/react'
import { TimelineRow, type RowContext } from '@/routes/run/session-rows'
import { useStore } from '@/store'
import type { SessionRow } from '@/store/session-rows'
import { alice, bob, roomMessage, run, serverInfo } from '@/test/fixtures'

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
  expect(screen.getByText(/^Agent mail · Types in \d+s$/)).toBeDefined()
  expect(screen.getByText(wake.body)).toBeDefined()
  expect(screen.getByRole('button', { name: 'Dismiss' })).toBeDefined()
  fireEvent.click(screen.getByRole('button', { name: 'Type it now' }))
  expect(decide).toHaveBeenCalledWith('wake_1', true)

  const refusal = 'the line was not typed and stays queued: scheduler: typed wake held: the terminal may have text that was not sent; send it with Enter and the line is typed after that'
  act(() => useStore.getState().setRoomActionError(wake.id, refusal))
  expect(screen.getByRole('alert').textContent).toBe(refusal)

  const takeControl = vi.fn()
  rerender(<TimelineRow item={{ kind: 'row', key: wake.id, row: { ...wake, deliverAfter: '2026-08-14T10:00:45Z' }, open: false }} ctx={{ ...ctx, steer: { takeControl } }} />)
  expect(screen.getByText('Agent mail · Waiting')).toBeDefined()
  fireEvent.click(screen.getByRole('button', { name: 'Take control to decide' }))
  expect(takeControl).toHaveBeenCalled()

  rerender(<TimelineRow item={{ kind: 'row', key: wake.id, row: { ...wake, delivery: 'Denied', deliverAfter: undefined }, open: false }} ctx={ctx} />)
  expect(screen.getByText('Agent mail · Dismissed')).toBeDefined()
  expect(screen.queryByText(wake.body)).toBeNull()
  expect(screen.queryByRole('button')).toBeNull()
})

it('shows your own queued message without a decision', () => {
  useStore.setState({ info: serverInfo, members: { [alice.id]: alice } })
  const ctx: RowContext = { runID: 'run_1', task: 'task', ownerID: alice.id, hasAgentTerminal: true, openTerminal: () => {}, reveal: () => {}, steer: { decide: vi.fn(async () => {}) } }
  const own: SessionRow = { kind: 'user', id: 'own', at: '2026-08-14T10:00:00Z', body: 'rebase first', authorID: alice.id, delivery: 'Queued', deliverAfter: '2099-01-01T00:00:00Z' }
  render(<TimelineRow item={{ kind: 'row', key: own.id, row: own, open: false }} ctx={ctx} />)
  expect(screen.getByText(/^Delivers in \d+s$/)).toBeDefined()
  expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull()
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
  const asked: SessionRow = { kind: 'request', id: 'q1', at: '2026-08-14T10:00:00Z', answer: 'reply', authorID: bob.id, via: 'ChatGPT', title: 'Bob asked', body: 'which port?', reply: { authorID: alice.id, via: 'the Assistant', body: '8080' } }
  const { container } = render(<TimelineRow item={{ kind: 'row', key: asked.id, row: asked, open: false }} ctx={ctx} />)
  expect(container.textContent?.replace(/\s+/g, ' ')).toContain("Bob (ChatGPT connector) asked: which port? · Alice's Assistant Assistant replied: 8080")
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

it('says a message held for a Standard session whose agent is not running is queued for that cause, with nothing to approve', () => {
  const held = roomMessage({ id: 'held', kind: 'steer_request', state: 'sent', agent_delivery: 'queued', actor_id: alice.id, body: 'rebase first' })
  useStore.setState({ info: serverInfo, members: { [alice.id]: alice }, roomActionError: {}, roomMessages: { run_1: [held] } })
  useStore.getState().upsertRun(run({ id: 'run_1', mode: 'tui', status: 'needs-attention', state: 'waiting', conversation_error: 'the agent exited with code 0; its terminal runs a shell' }))
  const ctx: RowContext = { runID: 'run_1', task: 'task', ownerID: alice.id, hasAgentTerminal: true, openTerminal: () => {}, reveal: () => {}, steer: { decide: vi.fn(async () => {}) } }
  const row: SessionRow = { kind: 'user', id: 'held', at: '2026-08-14T10:00:00Z', body: 'rebase first', authorID: alice.id, delivery: 'Queued' }
  render(<TimelineRow item={{ kind: 'row', key: row.id, row, open: false }} ctx={ctx} />)
  expect(screen.getByText('Queued: the agent is not running')).toBeDefined()
  expect(screen.queryByRole('button', { name: /Approve|Deliver now|decide/ })).toBeNull()
  act(() => useStore.getState().patchRun('run_1', { conversation_error: undefined }))
  expect(screen.queryByText('Queued: the agent is not running')).toBeNull()
})
