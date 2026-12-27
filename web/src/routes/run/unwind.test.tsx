import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as apiModule from '@/lib/api'
import { api } from '@/lib/api'
import type { SessionItem, SessionStreamAck } from '@/lib/session-types'
import type { Run } from '@/lib/types'
import { lookupRoute } from '@/routes/registry'
import '@/routes/run'
import { useStore } from '@/store'
import { item, resetItems, say, ScriptedSession, state } from '@/test/acp-stream'
import { agentInfo, alice, bob, roomMessage, run, serverInfo, workspace } from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

/** jsdom lays nothing out; the virtualizer learns sizes only from ResizeObserver. */
class SizedObserver {
  constructor(private readonly callback: ResizeObserverCallback) {}
  observe(target: Element) {
    const height = (target as HTMLElement).style.overflowY ? 4000 : 24
    const box = [{ blockSize: height, inlineSize: 736 }]
    this.callback([{ target, contentRect: { height, width: 736 }, borderBoxSize: box, contentBoxSize: box } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
  }
  unobserve() {}
  disconnect() {}
}

const offsetParent = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetParent')!
beforeAll(() => {
  Object.defineProperty(HTMLElement.prototype, 'offsetParent', { configurable: true, get() { return this.parentElement } })
})
afterAll(() => {
  Object.defineProperty(HTMLElement.prototype, 'offsetParent', offsetParent)
})

const wire: Run = run({ mode: 'acp', acp: true, harness: 'claude' })

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', SizedObserver)
  StubSocket.install()
  resetItems()
  useStore.setState({
    hydrated: true,
    info: serverInfo,
    members: { [alice.id]: alice, [bob.id]: bob },
    workspaces: { [workspace.id]: workspace },
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
  })
  vi.mocked(api.agentList).mockResolvedValue([agentInfo({ name: 'claude', display_name: 'Claude Code', unwindable: true })])
  vi.mocked(api.runUnwind).mockReset().mockResolvedValue(wire)
  vi.mocked(api.runACPCancel).mockReset().mockResolvedValue({})
})

afterEach(async () => {
  cleanup()
  await Promise.resolve()
  useStore.setState(useStore.getInitialState(), true)
})

const turn = (n: number, text: string) => [item('turn_start', n), say(n, 'user', text), say(n, 'assistant', `re ${text}`), item('turn_end', n, { stop_reason: 'end_turn' })]

function open(items: SessionItem[], ack: Partial<SessionStreamAck> = {}) {
  const View = lookupRoute('run')!
  useStore.getState().upsertRun(wire)
  const params = { runId: 'run_1', view: 'session' }
  useStore.setState({ route: { name: 'run', params } })
  render(<View params={params} />)
  const socket = StubSocket.opened.filter((s) => s.url.includes('/ws/acp/run_1')).at(-1)!
  return new ScriptedSession(socket).open({ has_control: true, control_session_id: 'tab', control_generation: 4, ...ack }, items)
}

const box = () => screen.getByRole<HTMLTextAreaElement>('combobox', { name: 'Message the agent', hidden: true })

it('goes back to the message picked with /unwind, puts its text in the box and offers the undo', async () => {
  const [one, two, three] = [turn(1, 'read the module'), turn(2, 'round the totals'), turn(3, 'now add tax')]
  const session = open([...one, ...two, ...three])
  const log = await screen.findByRole('log', { name: 'Chat' })
  await within(log).findAllByRole('button', { name: 'Unwind to here' })
  await userEvent.type(box(), '/unw')
  await userEvent.click(await screen.findByRole('option', { name: /Go back to an earlier message\. Stops running processes and subagents\./ }))
  expect(box().value).toBe('')
  const picker = await screen.findByRole('dialog', { name: 'Unwind to a message' })
  expect(within(picker).getAllByRole('option').map((option) => option.textContent)).toEqual([
    expect.stringContaining('now add tax'), expect.stringContaining('round the totals'), expect.stringContaining('read the module'),
  ])
  await userEvent.click(within(picker).getByRole('option', { name: /round the totals/ }))
  const ask = await screen.findByRole('alertdialog', { name: 'Unwind to before this message?' })
  expect(ask.textContent).toContain('The agent forgets this message and everything after it, 2 messages in all.')
  expect(ask.textContent).toContain('Stops everything the agent is running')
  await userEvent.click(within(ask).getByRole('button', { name: 'Unwind' }))
  await waitFor(() => expect(box().value).toBe('round the totals'))
  expect(api.runUnwind).toHaveBeenCalledWith('run_1', two[1]!.seq, {}, expect.objectContaining({ control_generation: 4 }))
  expect(api.runACPCancel).not.toHaveBeenCalled()

  const marker = item('unwind', 3, { unwind: { from: two[0]!.seq, messages: 2 } })
  session.items(marker)
  expect(await within(log).findByText('Unwound 2 messages')).toBeDefined()
  expect(within(log).queryByText('now add tax')).toBeNull()
  await userEvent.click(within(log).getByRole('button', { name: 'Show the unwound messages' }))
  expect(await within(log).findByText('now add tax')).toBeDefined()
  expect(within(log).getAllByRole('button', { name: 'Unwind to here' })).toHaveLength(1)
  await userEvent.click(within(log).getByRole('button', { name: 'Undo the unwind' }))
  await waitFor(() => expect(box().value).toBe(''))
  expect(api.runUnwind).toHaveBeenLastCalledWith('run_1', marker.seq, { undo: true }, expect.anything())
})

it('brings back whom the message mentions, who are told again when it is sent, and keeps the focus on Show', async () => {
  const [one, two] = [turn(1, 'read the module'), turn(2, 'ask Bob about it')]
  const mentions = [{ member_id: bob.id, start: 4, length: 3 }]
  const sent = roomMessage({ id: 'msg_2', kind: 'steer_request', body: 'ask Bob about it', mentions, idempotency_key: 'first', agent_delivery: 'delivered', created_at: two[1]!.time })
  vi.mocked(api.runInject).mockReset().mockResolvedValue({ message: { ...sent, id: 'msg_3', created_at: '2026-10-06T11:00:00Z' }, receipt: 'sent' })
  const session = open([...one, ...two])
  const log = await screen.findByRole('log', { name: 'Chat' })
  act(() => useStore.getState().upsertRoomMessage(sent))
  await waitFor(() => expect(within(log).getByText('@Bob')).toBeDefined())
  await userEvent.click((await within(log).findAllByRole('button', { name: 'Unwind to here' }))[1]!)
  await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Unwind' }))
  await waitFor(() => expect(box().value).toBe('ask @Bob about it'))
  session.items(item('unwind', 2, { unwind: { from: two[0]!.seq, messages: 1 } }))

  const show = await within(log).findByRole('button', { name: 'Show the unwound messages' })
  await userEvent.click(show)
  expect(await within(log).findByText('@Bob')).toBeDefined()
  await waitFor(() => expect(useStore.getState().sessionReveal.run_1).toBeUndefined())
  expect(document.activeElement).toBe(show)

  await userEvent.type(box(), '{Enter}')
  await waitFor(() => expect(api.runInject).toHaveBeenCalledOnce())
  const [, text, key, opts] = vi.mocked(api.runInject).mock.calls[0]!
  expect([text, opts?.mentions]).toEqual(['ask Bob about it', mentions])
  expect(key).not.toBe('first')
})

it('interrupts a running turn first, names what it stops and keeps the dialog with the server\'s refusal', async () => {
  vi.mocked(api.runUnwind).mockRejectedValueOnce(new Error('cannot unwind: the message did not start a turn'))
  const session = open([...turn(1, 'read the module'), item('turn_start', 2), say(2, 'user', 'run the suite')], {
    state: state({ turn_in_flight: true, tasks: [{ id: 't', description: 'npm run dev' }] }),
  })
  const log = await screen.findByRole('log', { name: 'Chat' })
  await userEvent.click((await within(log).findAllByRole('button', { name: 'Unwind to here' }))[1]!)
  const ask = await screen.findByRole('alertdialog')
  expect(within(ask).getByText('npm run dev')).toBeDefined()
  await userEvent.click(within(ask).getByRole('button', { name: 'Unwind' }))
  await waitFor(() => expect(api.runACPCancel).toHaveBeenCalledOnce())
  expect(api.runUnwind).not.toHaveBeenCalled()
  session.items(item('turn_end', 2, { stop_reason: 'cancelled' }))
  expect((await within(ask).findByRole('alert')).textContent).toMatch(/did not start a turn/)
  expect(box().value).toBe('')
})

it('offers to restore the files of a message that recorded them, once no turn runs', async () => {
  const files = (n: number) => item('files', n)
  const first = turn(1, 'read the module')
  const [start, prompt, ...rest] = turn(2, 'round the totals')
  const session = open([...first, start!, prompt!, files(2), ...rest, item('turn_start', 3), say(3, 'user', 'run the suite')], { state: state({ turn_in_flight: true }) })
  const log = await screen.findByRole('log', { name: 'Chat' })
  await userEvent.click((await within(log).findAllByRole('button', { name: 'Unwind to here' }))[0]!)
  let ask = await screen.findByRole('alertdialog')
  expect(ask.textContent).toContain('Files stay as they are.')
  expect(within(ask).queryByRole('button', { name: 'Unwind and restore files' })).toBeNull()
  await userEvent.click(within(ask).getByRole('button', { name: 'Cancel' }))

  await userEvent.click(within(log).getAllByRole('button', { name: 'Unwind to here' })[1]!)
  ask = await screen.findByRole('alertdialog')
  const restore = within(ask).getByRole<HTMLButtonElement>('button', { name: 'Unwind and restore files' })
  expect(restore.disabled).toBe(true)
  expect(ask.textContent).toContain('cancel and interrupt the agent first')
  session.items(item('turn_end', 3, { stop_reason: 'end_turn' }))
  session.send({ state: state({ turn_in_flight: false }) })
  await waitFor(() => expect(restore.disabled).toBe(false))
  vi.mocked(api.runUnwind).mockRejectedValueOnce(new Error('"notes.md" changed while the files were recorded'))
  await userEvent.click(restore)
  expect((await within(ask).findByRole('alert')).textContent).toMatch(/notes.md/)
  expect(api.runUnwind).toHaveBeenLastCalledWith('run_1', prompt!.seq, { restore_files: true }, expect.anything())
  await userEvent.click(within(ask).getByRole('button', { name: 'Unwind, keep files' }))
  await waitFor(() => expect(api.runUnwind).toHaveBeenLastCalledWith('run_1', prompt!.seq, {}, expect.anything()))
  session.items(item('unwind', 3, { unwind: { from: start!.seq, messages: 2, files: {} } }))
  expect(await within(log).findByText('Unwound 2 messages, files restored')).toBeDefined()
})

it('is not offered where the agent cannot', async () => {
  vi.mocked(api.agentList).mockResolvedValue([agentInfo({ name: 'claude', display_name: 'Claude Code' })])
  open(turn(1, 'read the module'))
  const log = await screen.findByRole('log', { name: 'Chat' })
  await within(log).findByText('read the module')
  await waitFor(() => expect(useStore.getState().agentList).not.toBeNull())
  expect(within(log).queryByRole('button', { name: 'Unwind to here' })).toBeNull()
})
