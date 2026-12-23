import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { api } from '@/lib/api'
import type { RoomMessage } from '@/lib/types'
import { useAttention } from '@/routes/needs-you/attention'
import { FrameFocusContext } from '@/routes/run/agent-context'
import { Notes } from '@/routes/run/note-thread'
import type { RunRoom } from '@/routes/run/room'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, attentionMention, bob, roomMessage, run, serverInfo, workspace } from '@/test/fixtures'

const record = toRecord(run())
const seen = vi.spyOn(api, 'runRoomMentionSeen')
const at = (n: number) => new Date(Date.UTC(2026, 7, 14, 10, n)).toISOString()
const note = (n: number, over: Partial<RoomMessage> = {}) => roomMessage({ id: `n${n}`, actor_id: bob.id, body: `note ${n}`, created_at: at(n), ...over })
const pending = () => useStore.getState().messageLandings[record.id]
const land = (messageID: string, kind: RoomMessage['kind'] = 'comment') => useStore.getState().landOnMessage(record.id, { messageID, kind })
const focused = () => document.activeElement?.closest('[data-slot=note]')?.textContent ?? ''

/** A room whose older messages come in `pages`, newest page first, after what the store holds. */
function room(pages: RoomMessage[][] = []) {
  const refresh = vi.fn<RunRoom['refresh']>(async () => useStore.getState().setRoomPage(record.id, []))
  const loadOlder = vi.fn<RunRoom['loadOlder']>(async () => {
    const page = pages.shift()!
    useStore.getState().setRoomPage(record.id, [...page].reverse(), pages.length ? `before-${pages.length}` : undefined, true)
  })
  return { note: vi.fn(), refresh, loadOlder } as unknown as RunRoom & { refresh: typeof refresh; loadOlder: typeof loadOlder }
}

const thread = (of: RunRoom, { focus = true, covered = false, wide = false } = {}) => (
  <FrameFocusContext value={focus}>
    <Notes run={record} room={of} nav={{ reveal: vi.fn() } as never} inset={false} covered={covered} focus={false} onFocused={vi.fn()} wide={wide} />
  </FrameFocusContext>
)

beforeEach(() => {
  seen.mockReset().mockResolvedValue({})
  useAttention.setState({ mentions: [], seen: new Set(), mentionErrors: {} })
  useStore.setState({
    info: serverInfo,
    members: { [alice.id]: alice, [bob.id]: bob },
    workspaces: { [workspace.id]: workspace },
    roomMessages: { [record.id]: Array.from({ length: 8 }, (_, i) => note(i + 1)) },
    roomPagination: { [record.id]: { initialized: true, exhausted: true } },
    roomNextBefore: {},
    roomLoading: {},
    roomError: {},
    deletedRoomIDs: {},
    messageLandings: {},
    failedNotes: {},
    detailsFolded: {},
  })
})

describe('landing on a note', () => {
  it('shows a note behind Show earlier, focuses it, marks its mention seen, and only once', async () => {
    useAttention.setState({ mentions: [attentionMention({ message_id: 'n1' })] })
    land('n1')
    const { rerender } = render(thread(room()))
    await waitFor(() => expect(focused()).toContain('note 1'))
    expect(pending()).toBeUndefined()
    expect(seen).toHaveBeenCalledExactlyOnceWith({ message_ids: ['n1'] })
    ;(document.activeElement as HTMLElement).blur()
    rerender(thread(room()))
    expect(document.activeElement).toBe(document.body)
  })

  it('finds a done note in Done and a reply under its question', async () => {
    const question = note(20, { id: 'q', kind: 'question' })
    useStore.setState({ roomMessages: { [record.id]: [
      ...Array.from({ length: 8 }, (_, i) => note(i + 1, { resolution: 'done', resolved_at: at(i + 1) })),
      question, note(21, { id: 'r', kind: 'reply', correlation_id: 'q', body: 'the reply' }),
    ] } })
    land('n1')
    render(thread(room()))
    await waitFor(() => expect(focused()).toContain('note 1'))
    expect(screen.getByRole('region', { name: 'Done' }).contains(document.activeElement)).toBe(true)
    act(() => land('r', 'reply'))
    await waitFor(() => expect(focused()).toContain('the reply'))
    expect(focused()).not.toContain('note 20')
  })

  it('reads the newest messages, then older pages until the note is there', async () => {
    useStore.setState({ roomPagination: { [record.id]: { initialized: true, exhausted: false } }, roomNextBefore: { [record.id]: 'before-3' } })
    const of = room([[note(-1)], [note(-2)], [note(-3)]])
    land('n-2')
    render(thread(of))
    await waitFor(() => expect(focused()).toContain('note -2'))
    expect(of.refresh).toHaveBeenCalledTimes(1)
    expect(of.loadOlder).toHaveBeenCalledTimes(2)
  })

  it('stops at a failed page and goes on after Retry', async () => {
    useStore.setState({ roomPagination: { [record.id]: { initialized: true, exhausted: false } }, roomNextBefore: { [record.id]: 'before-1' } })
    const of = room([[note(-1)]])
    const read = of.loadOlder.getMockImplementation()!
    of.loadOlder.mockImplementation(async () => {
      useStore.getState().setRoomError(record.id)
      await read()
    }).mockImplementationOnce(async () => useStore.getState().setRoomError(record.id, 'run.room.list: 500 boom'))
    land('n-1')
    render(thread(of))
    const alert = await screen.findByRole('alert')
    await act(async () => {})
    expect(of.loadOlder).toHaveBeenCalledTimes(1)
    expect(document.activeElement).toBe(alert)
    const retry = within(alert).getByRole('button', { name: 'Retry' })
    fireEvent.keyDown(alert, { key: 'Tab' })
    fireEvent.pointerDown(retry)
    fireEvent.click(retry)
    await waitFor(() => expect(focused()).toContain('note -1'))
  })

  it.each([
    ['every page was read', () => {}],
    ['it was deleted', () => useStore.setState({ deletedRoomIDs: { [record.id]: new Set(['gone']) } })],
    ['the server repeats a cursor', () => useStore.setState({ roomPagination: { [record.id]: { initialized: true, exhausted: false } }, roomNextBefore: { [record.id]: 'before-1' } })],
  ])('says the note is no longer here when %s, and leaves its mention unseen', async (_, given) => {
    given()
    const of = room()
    of.loadOlder.mockImplementation(async () => useStore.getState().setRoomPage(record.id, [], 'before-1', true))
    useAttention.setState({ mentions: [attentionMention({ message_id: 'gone' })] })
    land('gone')
    render(thread(of))
    const line = await screen.findByText('This note is no longer here.')
    expect(pending()).toBeUndefined()
    expect(seen).not.toHaveBeenCalled()
    act(() => land('n8'))
    await waitFor(() => expect(focused()).toContain('note 8'))
    expect(line.isConnected).toBe(false)
  })

  it.each(['wheel', 'touchStart', 'pointerDown', 'keyDown'] as const)('is given up on the person\'s own %s', async (act_) => {
    useStore.setState({ roomPagination: { [record.id]: { initialized: true, exhausted: false } }, roomNextBefore: { [record.id]: 'before-1' }, roomLoading: { [record.id]: true } })
    const of = room([[note(-1)]])
    land('n-1')
    render(thread(of))
    fireEvent[act_](document.body)
    expect(pending()).toBeUndefined()
    await act(async () => useStore.setState({ roomLoading: {} }))
    expect(of.loadOlder).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(document.body)
  })

  it('waits for the panel the route opened, once it shows', async () => {
    land('n1')
    const { rerender } = render(thread(room(), { focus: false }))
    await act(async () => {})
    expect(pending()).toBeDefined()
    rerender(thread(room(), { covered: true }))
    await act(async () => {})
    expect(pending()).toBeDefined()
    rerender(thread(room()))
    await waitFor(() => expect(focused()).toContain('note 1'))
  })

  it('says a chat message whose link does not say so is not a note here', async () => {
    useStore.setState({ roomMessages: { [record.id]: [note(1), note(2, { id: 's1', kind: 'steer_request' })] } })
    useStore.getState().landOnMessage(record.id, { messageID: 's1' })
    render(thread(room()))
    expect(await screen.findByText('This note is no longer here.')).toBeDefined()
    expect(pending()).toBeUndefined()
    expect(seen).not.toHaveBeenCalled()
  })

  it('leaves a chat message to Chat', async () => {
    const of = room()
    land('s1', 'steer_request')
    render(thread(of))
    await act(async () => {})
    expect(pending()).toBeDefined()
    expect(of.refresh).not.toHaveBeenCalled()
  })
})

it('lists an open note that mentions someone beside the floating cards, and counts it', () => {
  useStore.setState({ roomMessages: { [record.id]: [note(1), note(2, { body: 'Alice look', mentions: [{ member_id: alice.id, start: 0, length: 5 }] })] } })
  render(thread(room(), { wide: true }))
  expect(screen.getAllByRole('article').map((row) => row.textContent)).toEqual([expect.stringContaining('@Alice look')])
  expect(screen.getByRole('button', { name: /^Notes/ }).textContent).toBe('Notes 1')
})
