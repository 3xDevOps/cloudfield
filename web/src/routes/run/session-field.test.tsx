import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as apiModule from '@/lib/api'
import type { Run } from '@/lib/types'
import { lookupRoute } from '@/routes/registry'
import '@/routes/run'
import { useStore } from '@/store'
import { item, resetItems, say, ScriptedSession } from '@/test/acp-stream'
import { alice, run, serverInfo, workspace } from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

// Each test opens its own session: a session already opened in this window does not arrive again.
let next = 0

function open(over: Partial<Run> = {}) {
  const id = `run_field_${++next}`
  const View = lookupRoute('run')!
  useStore.getState().upsertRun(run({ id, mode: 'acp', acp: true, task: '', ...over }))
  const params = { runId: id, view: 'session' }
  useStore.setState({ route: { name: 'run', params } })
  const view = render(<View params={params} />)
  const session = () => new ScriptedSession(StubSocket.opened.filter((s) => s.url.includes(`/ws/acp/${id}`)).at(-1)!)
  return { view, session, again: () => render(<View params={params} />) }
}

const field = () => document.querySelector('[data-slot="stream-field"]')
const box = () => screen.getByRole('combobox', { name: /Message the agent/ })

function acted(active: boolean) {
  Object.defineProperty(navigator, 'userActivation', { configurable: true, value: { hasBeenActive: active, isActive: active } })
}

function reducedMotion(on: boolean) {
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({ matches: on && query.includes('reduce'), media: query, addEventListener: () => {}, removeEventListener: () => {} }) as unknown as MediaQueryList)
}

/** The keyframes each element was animated with. */
function animations() {
  const played: { el: Element; frames: Keyframe[] }[] = []
  const animate = Element.prototype.animate
  vi.spyOn(Element.prototype, 'animate').mockImplementation(function (this: Element, frames, options) {
    played.push({ el: this, frames: frames as Keyframe[] })
    return animate.call(this, frames, options)
  })
  return played
}

/** jsdom lays nothing out; the virtualizer learns sizes only from ResizeObserver. */
class SizedObserver {
  constructor(private readonly callback: ResizeObserverCallback) {}
  observe(target: Element) {
    const height = (target as HTMLElement).style.overflowY ? 4000 : 24
    const size = [{ blockSize: height, inlineSize: 736 }]
    this.callback([{ target, contentRect: { height, width: 736 }, borderBoxSize: size, contentBoxSize: size } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
  }
  unobserve() {}
  disconnect() {}
}

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', SizedObserver)
  StubSocket.install()
  resetItems()
  acted(true)
  useStore.setState({
    runs: {},
    info: serverInfo,
    members: { [alice.id]: alice },
    workspaces: { [workspace.id]: workspace },
    acpSessions: {},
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

describe('the field behind an empty Enhanced session', () => {
  it('shows behind a conversation with nothing in it and leaves at the first keystroke, for good', async () => {
    open().session().open()
    expect(await screen.findByRole('region', { name: 'Session overview' })).toBeDefined()
    expect(field()).not.toBeNull()
    await userEvent.type(box(), 'F')
    await waitFor(() => expect(field()).toBeNull())
    await userEvent.clear(box())
    expect(field()).toBeNull()
  })

  it('leaves at the first message from anyone, and does not come back for that session', async () => {
    const { session, view, again } = open()
    const stream = session().open()
    await screen.findByRole('region', { name: 'Session overview' })
    expect(field()).not.toBeNull()
    stream.items(item('turn_start', 1), say(1, 'user', 'Round the totals'))
    expect(await within(await screen.findByRole('log', { name: 'Chat' })).findByText('Round the totals')).toBeDefined()
    await waitFor(() => expect(field()).toBeNull())
    view.unmount()
    again()
    expect(field()).toBeNull()
  })

  it('is not drawn behind a conversation that has messages, nor for a Standard session', async () => {
    open().session().open({}, [item('turn_start', 1), say(1, 'user', 'Round the totals')])
    await screen.findByRole('log', { name: 'Chat' })
    expect(field()).toBeNull()
    cleanup()
    open({ mode: 'tui', acp: false })
    await act(() => new Promise((resolve) => setTimeout(resolve, 50)))
    expect(field()).toBeNull()
  })
})

describe('a session opened for the first time in this window', () => {
  const card = (played: ReturnType<typeof animations>) => played.filter(({ el }) => el.matches('[data-slot="chat-card"]'))
  const header = (played: ReturnType<typeof animations>) => played.filter(({ el }) => el.parentElement?.matches('[data-slot="pane-header"]'))

  it('settles its card in once, never fading it, and not on a return', async () => {
    const played = animations()
    const { view, session, again } = open()
    session().open()
    await screen.findByRole('region', { name: 'Session overview' })
    expect(card(played).map(({ frames }) => frames)).toEqual([[{ translate: '0 8px' }, { translate: '0 0' }]])
    expect(header(played).length).toBeGreaterThan(0)
    view.unmount()
    played.length = 0
    again()
    await screen.findByRole('region', { name: 'Session overview' })
    expect(card(played)).toEqual([])
    expect(header(played)).toEqual([])
  })

  it('does not move while the page loads, before the person has pressed or typed anything', async () => {
    acted(false)
    const played = animations()
    open().session().open()
    await screen.findByRole('region', { name: 'Session overview' })
    expect(card(played)).toEqual([])
    expect(header(played)).toEqual([])
  })

  it('raises its first message as it lands', async () => {
    const played = animations()
    open().session().open({}, [item('turn_start', 1), say(1, 'user', 'Round the totals')])
    const message = await within(await screen.findByRole('log', { name: 'Chat' })).findByText('Round the totals')
    expect(played.some(({ el, frames }) => el.contains(message) && el.matches('[data-slot="first-message"]') && 'opacity' in frames[0]!)).toBe(true)
  })

  it('only brightens its arriving parts under reduced motion, and keeps its card still', async () => {
    reducedMotion(true)
    const played = animations()
    open().session().open()
    await screen.findByRole('region', { name: 'Session overview' })
    expect(card(played)).toEqual([])
    const parts = header(played)
    expect(parts.length).toBeGreaterThan(0)
    for (const { frames } of parts) expect(frames.every((frame) => !('translate' in frame))).toBe(true)
  })
})
