import { addNote, feedback } from '@/routes/browser/feedback'
import { browseInDashboard, keepDashboardTold, listenToPopOuts, moveBack, popOut, showPopOut, usePopOuts } from '@/lib/pop-out'
import type { DevArtifact } from '@/lib/types'
import { useStore } from '@/store'
import { run } from '@/test/fixtures'

const channel = 'cloudfield:window'
const held = () => ({ closed: false, focus: vi.fn(), postMessage: vi.fn() }) as unknown as Window & { closed: boolean; postMessage: ReturnType<typeof vi.fn> }
const say = (data: object, source: Window, origin = window.location.origin) =>
  window.dispatchEvent(new MessageEvent('message', { data: { channel, ...data }, origin, source }))

beforeEach(() => {
  vi.useFakeTimers()
  usePopOuts.setState({}, true)
  useStore.getState().upsertRun(run())
  useStore.setState({ route: { name: 'board', params: {} } })
})
afterEach(() => {
  vi.runOnlyPendingTimers()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

it('opens one window per view, brings it up when asked again, and forgets it once it closed', () => {
  const popped = held()
  const open = vi.spyOn(window, 'open').mockReturnValue(popped)
  expect(popOut('run_1', 'browser')).toBe(true)
  expect(open.mock.calls[0]![0]).toBe('/?run=run_1&view=browser&window=1')
  expect(popOut('run_1', 'browser')).toBe(true)
  expect(open).toHaveBeenCalledTimes(1)
  expect(popped.focus).toHaveBeenCalled()
  popped.closed = true
  vi.advanceTimersByTime(1000)
  expect(usePopOuts.getState()).toEqual({})
  expect(showPopOut('run_1', 'browser')).toBe(false)
})

it('keeps the view in the dashboard when the browser blocks the window', () => {
  vi.spyOn(window, 'open').mockReturnValue(null)
  expect(popOut('run_1', 'changes')).toBe(false)
  expect(usePopOuts.getState()).toEqual({})
})

it('sends a link into a popped-out view to its window and any other to the dashboard', () => {
  const popped = held()
  vi.spyOn(window, 'open').mockReturnValue(popped)
  popOut('run_1', 'changes')
  const params = { runId: 'run_1', view: 'changes', file: 'README.md' }
  useStore.getState().navigate('run', params)
  expect(popped.postMessage).toHaveBeenCalledWith({ channel, type: 'show', params }, window.location.origin)
  expect(useStore.getState().route.name).toBe('board')
  useStore.getState().navigate('run', { runId: 'run_1', view: 'session' })
  expect(useStore.getState().route.params.view).toBe('session')
})

it('learns of a window again after a reload, takes its view back, and heeds no other origin', () => {
  const navigate = vi.fn()
  const browser = vi.fn()
  vi.spyOn(window, 'focus').mockImplementation(() => {})
  const stop = listenToPopOuts({ navigate, browser, publish: vi.fn(), answer: vi.fn() })
  const popped = held()
  say({ type: 'here', runId: 'run_1', view: 'terminal' }, popped, 'https://elsewhere.example')
  say({ type: 'navigate', name: 'settings', params: {} }, popped, 'https://elsewhere.example')
  expect(usePopOuts.getState()).toEqual({})
  expect(navigate).not.toHaveBeenCalled()
  say({ type: 'here', runId: 'run_1', view: 'terminal' }, popped)
  expect(usePopOuts.getState()).toEqual({ 'run_1 terminal': popped })
  say({ type: 'back', runId: 'run_1', view: 'terminal' }, popped)
  expect(popped.postMessage).toHaveBeenLastCalledWith({ channel, type: 'taken' }, window.location.origin)
  expect(usePopOuts.getState()).toEqual({})
  expect(navigate).toHaveBeenCalledWith('run', { runId: 'run_1', view: 'terminal' })
  stop()
})

it('hands unsent annotations and where the page runs to the window once, and takes them back as it closes', () => {
  const stop = listenToPopOuts({ navigate: vi.fn(), browser: vi.fn(), publish: vi.fn(), answer: vi.fn() })
  const popped = held()
  const shot = (id: string) => addNote('run_1', { kind: 'screenshot', id, body: 'Too wide', page: { url: 'http://localhost:3000/', width: 800, height: 600 }, artifact: { id } as DevArtifact })
  useStore.setState({ browserOnServer: { run_1: true }, browserPresets: { run_1: 'phone' } })
  shot('first')
  say({ type: 'here', runId: 'run_1', view: 'browser', first: true }, popped)
  const [[sent]] = popped.postMessage.mock.calls
  expect(sent).toMatchObject({ type: 'carry', carried: { feedback: { notes: [{ id: 'first' }] }, onServer: true, preset: 'phone' } })
  expect(feedback('run_1').notes).toEqual([])
  // Later it only says it is still there: nothing written here meanwhile is pulled away.
  shot('second')
  say({ type: 'here', runId: 'run_1', view: 'browser' }, popped)
  expect(popped.postMessage).toHaveBeenLastCalledWith({ channel, type: 'heard' }, window.location.origin)
  expect(feedback('run_1').notes).toHaveLength(1)
  say({ type: 'left', runId: 'run_1', view: 'browser', carried: { ...sent.carried, onServer: false, preset: null } }, popped)
  expect(feedback('run_1').notes.map((note) => note.id)).toEqual(['second', 'first'])
  expect(useStore.getState().browserOnServer).toEqual({})
  stop()
})

describe('in the window', () => {
  const own = { runId: 'run_1', view: 'browser' as const }
  const setOpener = (opener: Window | null) => Object.defineProperty(window, 'opener', { configurable: true, value: opener })
  afterEach(() => setOpener(null))

  it('moves back only to a dashboard that still answers, and otherwise keeps what it holds', () => {
    const close = vi.spyOn(window, 'close').mockImplementation(() => {})
    const dashboard = held()
    setOpener(dashboard)
    const ready = vi.fn()
    const stop = keepDashboardTold(own, { ready, show: vi.fn() })
    expect(dashboard.postMessage).toHaveBeenCalledWith({ channel, type: 'here', first: true, ...own }, window.location.origin)
    say({ type: 'carry' }, dashboard)
    expect(ready).toHaveBeenCalled()
    // Its tab went to another site: it is open, and nothing here reaches it.
    vi.advanceTimersByTime(4000)
    moveBack(own)
    expect(close).not.toHaveBeenCalled()
    say({ type: 'heard' }, dashboard)
    addNote('run_1', { kind: 'screenshot', id: 'kept', body: 'Too wide', page: { url: 'http://localhost:3000/', width: 800, height: 600 }, artifact: { id: 'kept' } as DevArtifact })
    moveBack(own)
    // Sent is not received: the note is here again when nobody took it.
    expect(close).not.toHaveBeenCalled()
    vi.advanceTimersByTime(1600)
    expect(feedback('run_1').notes.map((note) => note.id)).toContain('kept')
    say({ type: 'heard' }, dashboard)
    moveBack(own)
    say({ type: 'taken' }, dashboard)
    expect(close).toHaveBeenCalledTimes(1)
    stop()
  })

  it('opens a link in a new dashboard once its own closed', () => {
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    setOpener(Object.assign(held(), { closed: true }))
    browseInDashboard('run_1', 'http://localhost:3000', '/?run=run_1&view=browser')
    expect(open).toHaveBeenCalledWith('/?run=run_1&view=browser', '_blank')
  })
})
