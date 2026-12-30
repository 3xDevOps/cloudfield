import { addNote, feedback } from '@/routes/browser/feedback'
import { listenToPopOuts, popOut, showPopOut, usePopOuts } from '@/lib/pop-out'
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
  expect(popOut('run_1', 'files')).toBe(false)
  expect(usePopOuts.getState()).toEqual({})
})

it('sends a link into a popped-out view to its window and any other to the dashboard', () => {
  const popped = held()
  vi.spyOn(window, 'open').mockReturnValue(popped)
  popOut('run_1', 'files')
  const params = { runId: 'run_1', view: 'files', file: 'README.md' }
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
  const stop = listenToPopOuts({ navigate, browser })
  const popped = held()
  say({ type: 'here', runId: 'run_1', view: 'terminal' }, popped, 'https://elsewhere.example')
  say({ type: 'navigate', name: 'settings', params: {} }, popped, 'https://elsewhere.example')
  expect(usePopOuts.getState()).toEqual({})
  expect(navigate).not.toHaveBeenCalled()
  say({ type: 'here', runId: 'run_1', view: 'terminal' }, popped)
  expect(usePopOuts.getState()).toEqual({ 'run_1 terminal': popped })
  say({ type: 'back', runId: 'run_1', view: 'terminal' }, popped)
  expect(usePopOuts.getState()).toEqual({})
  expect(navigate).toHaveBeenCalledWith('run', { runId: 'run_1', view: 'terminal' })
  stop()
})

it('hands unsent annotations to the window, leaves none behind, and takes them back as it closes', () => {
  const stop = listenToPopOuts({ navigate: vi.fn(), browser: vi.fn() })
  const popped = held()
  addNote('run_1', { kind: 'screenshot', id: 'shot', body: 'Too wide', page: { url: 'http://localhost:3000/', width: 800, height: 600 }, artifact: { id: 'shot' } as DevArtifact })
  say({ type: 'here', runId: 'run_1', view: 'browser' }, popped)
  const [[sent]] = popped.postMessage.mock.calls
  expect(sent).toMatchObject({ type: 'carry', carried: { notes: [{ id: 'shot' }] } })
  expect(feedback('run_1').notes).toEqual([])
  // It says so every two seconds; there is nothing more to hand over.
  say({ type: 'here', runId: 'run_1', view: 'browser' }, popped)
  expect(popped.postMessage).toHaveBeenCalledTimes(1)
  say({ type: 'left', runId: 'run_1', view: 'browser', carried: sent.carried }, popped)
  expect(feedback('run_1').notes).toHaveLength(1)
  stop()
})
