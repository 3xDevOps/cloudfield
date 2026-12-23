import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type * as apiModule from '@/lib/api'
import { MentionText } from '@/components/mentions/mention-text'
import { ClampedBody, LandedRow } from '@/components/ui/timeline'
import { api } from '@/lib/api'
import type { SessionHistory, SessionItem } from '@/lib/session-types'
import type { RoomMessage } from '@/lib/types'
import { useAttention } from '@/routes/needs-you/attention'
import { lookupRoute } from '@/routes/registry'
import '@/routes/run'
import { useStore } from '@/store'
import { item, resetItems, say, ScriptedSession, state } from '@/test/acp-stream'
import { alice, attentionMention, bob, roomMessage, run, serverInfo, workspace } from '@/test/fixtures'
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
    const height = (target as HTMLElement).style.overflowY ? 240 : 24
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

const ask = 'Alice look at the totals'
/** Bob's message that mentions Alice, as the room holds it. */
const mention = (over: Partial<RoomMessage> = {}) => roomMessage({
  id: 'msg_ask', kind: 'steer_request', actor_id: bob.id, body: ask, mentions: [{ member_id: alice.id, start: 0, length: 5 }], agent_delivery: 'delivered', ...over,
})
const frames = (items: SessionItem[]) => items.map((it) => ({ seq: it.seq, item: it }))
const replies = (count: number) => Array.from({ length: count }, (_, n) => say(1, 'assistant', `Reply ${n}`))

/** The agent's log: Bob's message, then a long reply. */
function longSession(length = 120) {
  const [start, prompt] = [item('turn_start', 1), say(1, 'user', ask)]
  return { start, prompt, rest: [...replies(length), item('turn_end', 1, { stop_reason: 'end_turn' })] }
}

const land = () => useStore.getState().landOnMessage('run_1', { messageID: 'msg_ask', kind: 'steer_request' })
const pending = () => useStore.getState().messageLandings.run_1
const socket = () => new ScriptedSession(StubSocket.opened.filter((s) => s.url.includes('/ws/acp/run_1')).at(-1)!)
const landed = () => waitFor(() => {
  const row = document.activeElement?.closest('[role=article]')
  expect(row?.textContent).toContain('@Alice look at the totals')
  return row as HTMLElement
})

function open(view = 'session') {
  const View = lookupRoute('run')!
  useStore.getState().upsertRun(run({ mode: 'acp', acp: true }))
  const Routed = () => <View params={useStore((s) => s.route.params)} />
  useStore.setState({ route: { name: 'run', params: { runId: 'run_1', view } } })
  render(<Routed />)
}

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', SizedObserver)
  StubSocket.install()
  resetItems()
  vi.spyOn(Element.prototype, 'scrollTo').mockImplementation(function (this: Element, to: ScrollToOptions) {
    this.scrollTop = to.top ?? this.scrollTop
    setTimeout(() => fireEvent.scroll(this))
  } as typeof Element.prototype.scrollTo)
  vi.mocked(api.runRoomList).mockReset().mockResolvedValue({ messages: [] })
  vi.mocked(api.runACPHistory).mockReset()
  vi.mocked(api.runRoomMentionSeen).mockReset().mockResolvedValue({})
  useAttention.setState({ mentions: [attentionMention({ message_id: 'msg_ask', kind: 'steer_request' })], seen: new Set(), mentionErrors: {} })
  useStore.setState({
    detailsOpen: false,
    runs: {},
    info: serverInfo,
    members: { [alice.id]: alice, [bob.id]: bob },
    workspaces: { [workspace.id]: workspace },
    roomMessages: {},
    acpSessions: {},
    messageLandings: {},
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
  })
})

afterEach(async () => {
  cleanup()
  await Promise.resolve()
  useStore.setState(useStore.getInitialState(), true)
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('landing on a chat message', () => {
  it('leaves the end of an open session for the message, focuses it and marks its mention seen', async () => {
    const { start, prompt, rest } = longSession()
    open()
    socket().open({}, [start, prompt, ...rest])
    act(() => useStore.getState().upsertRoomMessage(mention({ created_at: prompt.time })))
    const log = await screen.findByRole('log', { name: 'Chat' })
    expect(await within(log).findByText('Reply 119')).toBeDefined()
    expect(within(log).queryByText('@Alice')).toBeNull()
    act(land)
    const row = await landed()
    expect(row.querySelector('[data-you]')?.textContent).toBe('@Alice')
    expect(pending()).toBeUndefined()
    expect(api.runRoomMentionSeen).toHaveBeenCalledExactlyOnceWith({ message_ids: ['msg_ask'] })
    expect(screen.getByRole('button', { name: 'Jump to latest' })).toBeDefined()
  })

  it('reads older messages, then the agent\'s older log, until the message has its place', async () => {
    const { start, prompt, rest } = longSession()
    const older = Promise.withResolvers<SessionHistory>()
    vi.mocked(api.runRoomList).mockImplementation(async ({ before }) => (before ? { messages: [mention({ created_at: prompt.time })] } : { messages: [], next_before: 'page_2' }))
    vi.mocked(api.runACPHistory).mockReturnValue(older.promise)
    land()
    open()
    socket().open({ oldest_seq: rest[0]!.seq }, rest)
    const log = await screen.findByRole('log', { name: 'Chat' })
    await waitFor(() => expect(useStore.getState().roomMessages.run_1).toHaveLength(1))
    expect(await within(log).findByText('Loading earlier…')).toBeDefined()
    expect(within(log).queryByText('@Alice')).toBeNull()
    expect(pending()).toBeDefined()
    await act(async () => older.resolve({ frames: frames([start, prompt]), oldest_seq: start.seq }))
    await landed()
    expect(pending()).toBeUndefined()
  })

  it('stops at a failed read with its error, and goes on after Retry', async () => {
    const { start, prompt, rest } = longSession()
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [mention({ created_at: prompt.time })] })
    vi.mocked(api.runACPHistory).mockRejectedValueOnce(new Error('run.acp.history: 500 boom')).mockResolvedValue({ frames: frames([start, prompt]), oldest_seq: start.seq })
    land()
    open()
    socket().open({ oldest_seq: rest[0]!.seq }, rest)
    expect(await screen.findByText('run.acp.history: 500 boom')).toBeDefined()
    await act(async () => {})
    expect(api.runACPHistory).toHaveBeenCalledTimes(1)
    const retry = screen.getByRole('button', { name: 'Retry' })
    fireEvent.keyDown(document.activeElement!, { key: 'Tab' })
    fireEvent.pointerDown(retry)
    fireEvent.click(retry)
    await landed()
  })

  it('is given up on the person\'s own press while it is looked for', async () => {
    const { start, prompt, rest } = longSession()
    const older = Promise.withResolvers<SessionHistory>()
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [mention({ created_at: prompt.time })] })
    vi.mocked(api.runACPHistory).mockReturnValue(older.promise)
    land()
    open()
    socket().open({ oldest_seq: rest[0]!.seq }, rest)
    const log = await screen.findByRole('log', { name: 'Chat' })
    await waitFor(() => expect(api.runACPHistory).toHaveBeenCalled())
    fireEvent.wheel(log)
    expect(pending()).toBeUndefined()
    await act(async () => older.resolve({ frames: frames([start, prompt]), oldest_seq: start.seq }))
    expect(document.activeElement?.closest('[role=article]') ?? null).toBeNull()
    expect(api.runRoomMentionSeen).not.toHaveBeenCalled()
  })

  it.each([
    ['was never here', undefined],
    ['its author took back', mention({ state: 'cancelled' })],
  ])('says a message that %s is no longer here, at the end of the chat', async (_, message) => {
    const { rest } = longSession()
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: message ? [message] : [] })
    land()
    open()
    socket().open({}, rest)
    expect(await screen.findByText('This message is no longer here.')).toBeDefined()
    expect(pending()).toBeUndefined()
    expect(api.runRoomMentionSeen).not.toHaveBeenCalled()
    expect(within(screen.getByRole('log', { name: 'Chat' })).getByText('Reply 119')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByText('This message is no longer here.')).toBeNull()
  })

  it('waits while Trace hides the chat', async () => {
    const { start, prompt, rest } = longSession()
    open()
    socket().open({}, [start, prompt, ...rest])
    act(() => useStore.getState().upsertRoomMessage(mention({ created_at: prompt.time })))
    act(() => useStore.getState().navigate('run', { runId: 'run_1', view: 'trace' }))
    act(land)
    await act(async () => {})
    expect(pending()).toBeDefined()
    act(() => useStore.getState().navigate('run', { runId: 'run_1', view: 'session' }))
    await landed()
  })

  it('opens the part an unwind folded away, and lands on the message in it', async () => {
    const { start, prompt, rest } = longSession()
    open()
    socket().open({ oldest_seq: start.seq }, [start, prompt, ...rest, item('unwind', 1, { unwind: { from: start.seq, messages: 1 } })])
    act(() => useStore.getState().upsertRoomMessage(mention({ created_at: prompt.time })))
    const log = await screen.findByRole('log', { name: 'Chat' })
    expect(await within(log).findByRole('button', { name: 'Show the unwound messages' })).toBeDefined()
    expect(within(log).queryByText('@Alice')).toBeNull()
    act(land)
    await landed()
    expect(within(log).getByRole('button', { name: 'Hide the unwound messages' })).toBeDefined()
    expect(screen.queryByText('This message is no longer here.')).toBeNull()
    expect(api.runACPHistory).not.toHaveBeenCalled()
  })

  it('gives the words sent again after an unwind their own message, beside the one taken out', async () => {
    const { start, prompt, rest } = longSession()
    const unwind = item('unwind', 1, { unwind: { from: start.seq, messages: 1 } })
    const again = [item('turn_start', 2), say(2, 'user', ask)]
    open()
    socket().open({}, [start, prompt, ...rest, unwind, ...again])
    act(() => {
      useStore.getState().upsertRoomMessage(mention({ created_at: prompt.time }))
      useStore.getState().upsertRoomMessage(mention({ id: 'msg_again', created_at: again[1]!.time }))
    })
    const log = await screen.findByRole('log', { name: 'Chat' })
    await waitFor(() => expect(within(log).getAllByText('@Alice')).toHaveLength(1))
    act(() => useStore.getState().landOnMessage('run_1', { messageID: 'msg_again', kind: 'steer_request' }))
    await landed()
    expect(within(log).getByRole('button', { name: 'Show the unwound messages' })).toBeDefined()
    expect(api.runRoomMentionSeen).toHaveBeenCalledExactlyOnceWith({ message_ids: ['msg_again'] })
  })

  it.each([['idle', false], ['working', true]])('follows the end again once the person replies, with the agent %s', async (_, turn_in_flight) => {
    const before = longSession(20).rest
    const [start, prompt] = [item('turn_start', 2), say(2, 'user', ask)]
    open()
    const session = socket().open({ state: state({ turn_in_flight }) }, [...before, start, prompt])
    act(() => useStore.getState().upsertRoomMessage(mention({ created_at: prompt.time })))
    act(land)
    await landed()
    act(() => useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_reply', kind: 'steer_request', body: 'on it', created_at: new Date(Date.parse(prompt.time) + 500).toISOString() })))
    session.items(...Array.from({ length: 120 }, (_, n) => say(2, 'assistant', `Answer ${n}`)))
    expect(await screen.findByText('Answer 119', undefined, { timeout: 4000 })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Jump to latest' })).toBeNull()
  })

  it('stays at a message near the end while the reply to it streams', async () => {
    const before = longSession().rest
    const [start, prompt] = [item('turn_start', 2), say(2, 'user', ask)]
    open()
    const session = socket().open({ state: state({ turn_in_flight: true }) }, [...before, start, prompt])
    act(() => useStore.getState().upsertRoomMessage(mention({ created_at: prompt.time })))
    act(land)
    const row = await landed()
    session.items(...Array.from({ length: 120 }, (_, n) => say(2, 'assistant', `Answer ${n}`)))
    expect(await screen.findByRole('button', { name: 'Jump to latest' })).toBeDefined()
    expect(row.isConnected).toBe(true)
    expect(screen.queryByText('Answer 119')).toBeNull()
  })
})

it.each([
  ['opens for a landing on a name it hides', true, 300, 'Show less'],
  ['stays shut for a landing on a name it shows', true, 40, 'Show more'],
  ['stays shut without a landing', false, 300, 'Show more'],
])('a long message %s', (_, landing, top, button) => {
  vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockReturnValue(500)
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    return DOMRect.fromRect(this.matches('[data-you]') ? { y: top, height: 20 } : { height: 176 })
  })
  render(<LandedRow value={landing}><ClampedBody><MentionText body="Long words, Alice" mentions={[{ member_id: alice.id, start: 12, length: 5 }]} /></ClampedBody></LandedRow>)
  expect(screen.getByRole('button').textContent).toBe(button)
})
