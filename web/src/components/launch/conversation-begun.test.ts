import { conversationBegun } from '@/components/launch/conversation-begun'
import type { Run } from '@/lib/types'
import { useStore } from '@/store'
import { sessionStreamOpen } from '@/store/session-stream'
import { item, resetItems, say, ScriptedSession } from '@/test/acp-stream'
import { run } from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'

const id = 'run_begun'
const settle = () => new Promise((resolve) => setTimeout(resolve, 20))

let release: (() => void) | undefined

function launch(over: Partial<Run> = {}) {
  useStore.getState().upsertRun(run({ id, mode: 'acp', acp: true, status: 'running', task: 'Round the totals', ...over }))
  const begun = vi.fn()
  void conversationBegun(id).then((done) => {
    release = done
    begun()
  })
  return { begun, stream: new ScriptedSession(StubSocket.opened.filter((s) => s.url.includes(`/ws/acp/${id}`)).at(-1)!) }
}

beforeEach(() => {
  StubSocket.install()
  resetItems()
  useStore.setState({ runs: {}, acpSessions: {}, route: { name: 'launch', params: {} } })
})

afterEach(() => {
  release?.()
  release = undefined
  useStore.setState(useStore.getInitialState(), true)
  vi.unstubAllGlobals()
})

it('waits until the agent has taken the task, and keeps the stream open until it is let go', async () => {
  const { begun, stream } = launch()
  stream.open({ live: false, starting: true })
  await settle()
  expect(begun).not.toHaveBeenCalled()
  stream.open({})
  stream.items(item('turn_start', 1))
  await settle()
  expect(begun).not.toHaveBeenCalled()
  stream.items(say(1, 'user', 'Round the totals'))
  await vi.waitFor(() => expect(begun).toHaveBeenCalled())
  expect(sessionStreamOpen(id)).toBe(true)
  release!()
  release = undefined
  expect(sessionStreamOpen(id)).toBe(false)
})

it('counts a conversation replayed without its start as begun', async () => {
  const { begun, stream } = launch()
  stream.open({ oldest_seq: 40, seq: 60 }, [say(1, 'assistant', 'Still on it')].map((it) => ({ ...it, seq: 60 })))
  await vi.waitFor(() => expect(begun).toHaveBeenCalled())
})

describe('after New session is left, when asked to', () => {
  const started = () => useStore.getState().upsertRun(run({ id, mode: 'acp', acp: true, status: 'running', task: 'Round the totals' }))
  const away = () => {
    const begun = vi.fn()
    void conversationBegun(id, true).then((done) => {
      release = done
      begun()
    })
    return begun
  }
  const taken = () => [item('turn_start', 1), say(1, 'user', 'Round the totals')]

  beforeEach(() => useStore.setState({ route: { name: 'board', params: {} } }))

  it('goes on', async () => {
    started()
    const begun = away()
    await settle()
    expect(begun).not.toHaveBeenCalled()
    new ScriptedSession(StubSocket.last()).open({}, taken())
    await vi.waitFor(() => expect(begun).toHaveBeenCalled())
  })

  it('does not take a stream opened before the agent began to start for one that did not', async () => {
    started()
    const begun = away()
    await settle()
    const stream = new ScriptedSession(StubSocket.last())
    stream.open({ live: false, starting: false })
    await settle()
    expect(begun).not.toHaveBeenCalled()
    stream.items(...taken())
    await vi.waitFor(() => expect(begun).toHaveBeenCalled())
  })

  it('reads a launch kept for room once it starts', async () => {
    const begun = away()
    await settle()
    expect(begun).not.toHaveBeenCalled()
    expect(StubSocket.opened).toHaveLength(0)
    started()
    await vi.waitFor(() => expect(StubSocket.opened).toHaveLength(1))
    new ScriptedSession(StubSocket.last()).open({}, taken())
    await vi.waitFor(() => expect(begun).toHaveBeenCalled())
  })
})

it('needs only a live agent when there is no task', async () => {
  const { begun, stream } = launch({ task: '' })
  stream.open({})
  await vi.waitFor(() => expect(begun).toHaveBeenCalled())
})

it.each([
  ['the agent does not start', (stream: ScriptedSession) => stream.open({ live: false, starting: false })],
  ['the session needs something', () => useStore.getState().upsertRun(run({ id, mode: 'acp', acp: true, status: 'needs-attention', status_seq: 9, task: 'Round the totals' }))],
  ['the session ends', () => useStore.getState().upsertRun(run({ id, mode: 'acp', acp: true, status: 'failed', status_seq: 9, task: 'Round the totals' }))],
  ['New session is left', () => useStore.setState({ route: { name: 'board', params: {} } })],
])('stops waiting when %s', async (_, happens) => {
  const { begun, stream } = launch()
  await settle()
  expect(begun).not.toHaveBeenCalled()
  happens(stream)
  await vi.waitFor(() => expect(begun).toHaveBeenCalled())
})
