import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { preloadChunks } from '@/components/lazy-chunk'
import type * as apiModule from '@/lib/api'
import { api } from '@/lib/api'
import { bindRouteToUrl, routeFromQuery } from '@/lib/url-state'
import type { Run } from '@/lib/types'
import { ShortcutsDialog } from '@/components/shortcuts'
import type * as xtermHostModule from '@/components/xterm-host'
import { openRunLink } from '@/routes/browser/open'
import { openInFiles } from '@/routes/files/open'
import { openMention } from '@/routes/needs-you/attention'
import { lookupRoute } from '@/routes/registry'
import { useRunRoom } from '@/routes/run/room'
import '@/routes/run'
import { useStore } from '@/store'
import { optimisticDeadlineMs } from '@/store/optimistic'
import { diffSnapshot, initialDiff } from '@/store/diff'
import { emptyTiles } from '@/store/tiles'
import { applyEvent } from '@/store/sync'
import { agentInfo, alice, assistantOn, bob, fakeApi, roomMessage, run, serverInfo, workspace } from '@/test/fixtures'
import { ApiError } from '@/lib/api'
import { ScriptedSession } from '@/test/acp-stream'
import { openSelect, pickOption } from '@/test/select'
import { StubSocket } from '@/test/stub-socket'
import { atViewport } from '@/test/viewport'

// A real xterm costs each mount of a run view most of its jsdom time; a case
// that never reads the agent terminal turns it off.
const xterm = vi.hoisted(() => ({ enabled: true }))
vi.mock('@/components/xterm-host', async (importOriginal) => {
  const actual = await importOriginal<typeof xtermHostModule>()
  return { ...actual, useXterm: (options: Parameters<typeof actual.useXterm>[0] = {}) => actual.useXterm({ ...options, enabled: xterm.enabled && options.enabled !== false }) }
})

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

function open(over: Partial<Run> = {}, view?: string) {
  const View = lookupRoute('run')!
  useStore.getState().upsertRun(run(over))
  const params: Record<string, string> = view ? { runId: 'run_1', view } : { runId: 'run_1' }
  useStore.setState({ route: { name: 'run', params } })
  return render(<View params={params} />)
}

/** `open`, with the frame following the route as the app does. */
function follow(over: Partial<Run> = {}, view?: string) {
  const View = lookupRoute('run')!
  const Routed = () => <View params={useStore((s) => s.route.params)} />
  useStore.getState().upsertRun(run(over))
  useStore.setState({ route: { name: 'run', params: view ? { runId: 'run_1', view } : { runId: 'run_1' } } })
  return render(<Routed />)
}

/** Acknowledges the agent terminal's attach, with or without the lease. */
function attached(write = false) {
  act(() => {
    const socket = StubSocket.last()
    socket.onopen?.()
    socket.onmessage?.({ data: JSON.stringify({ ok: true, cols: 80, rows: 24, has_control: write, control_generation: write ? 3 : 0 }) })
  })
}

function rerouted(view: string) {
  const View = lookupRoute('run')!
  act(() => useStore.getState().navigate('run', { runId: 'run_1', view }))
  return <View params={useStore.getState().route.params} />
}

/** Lays every element out at this size, which jsdom never does, so the column of panels has room. */
function wide() {
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(DOMRect.fromRect({ width: 1400, height: 800 }))
}

const mainView = () => within(screen.getByRole('tablist', { name: 'Main view' }))
/** The view the Main view tab marks as current; none while panels cover it. */
const current = () => mainView().queryByRole('tab', { selected: true })?.getAttribute('aria-label')
/** Radix tabs switch on the press. */
const show = (name: string) => fireEvent.mouseDown(mainView().getByRole('tab', { name }))
const panelSwitch = (name: string) => within(screen.getByRole('group', { name: 'Panels' })).getByRole('button', { name })

/** The views on offer: the Main view tab's, then the panel switches'. */
function offered() {
  const group = screen.queryByRole('group', { name: 'Panels' })
  return [...mainView().getAllByRole('tab').map((tab) => tab.getAttribute('aria-label')), ...(group ? within(group).getAllByRole('button').map((button) => button.getAttribute('aria-label')) : [])]
}

beforeAll(() => preloadChunks())

beforeEach(() => {
  xterm.enabled = true
  StubSocket.install()
  useStore.setState({
    hydrated: true,
    detailsOpen: false,
    detailsFolded: {},
    runs: {},
    info: serverInfo,
    members: { [alice.id]: alice, [bob.id]: bob },
    workspaces: { [workspace.id]: workspace },
    roomMessages: {},
    noteDrafts: {},
    noteKeys: {},
    failedNotes: {},
    roomStatus: {},
    roomStatusControl: {},
    runViewMemory: {},
    tiles: emptyTiles(),
    browserRequests: {},
    diffs: {},
    sessionLogs: {},
    agentList: null,
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
  })
})

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('run frame', () => {
  it('opens a Standard run on its terminal and names the agent and mode', async () => {
    open()
    expect(current()).toBe('Terminal')
    expect(screen.getByRole('heading', { level: 1, name: 'rewrite the checkout flow' })).toBeDefined()
    await waitFor(() => expect(screen.getByRole('banner').textContent).toContain('Claude Code · Standard'))
    expect(StubSocket.opened).toHaveLength(1)
  })

  it('names the account a usage fallback moved the run to', async () => {
    open({ account_member_id: bob.id, requested_account_member_id: alice.id })
    await waitFor(() => expect(screen.getByRole('banner').textContent).toContain("On Bob's account (fallback)"))
  })

  it('keeps a fallback with no login among the parts that wrap away, and off a narrow row, as before logins', async () => {
    const view = open({ account_member_id: bob.id, requested_account_member_id: alice.id })
    const line = await within(screen.getByRole('banner')).findByText("On Bob's account (fallback)")
    expect(line.closest('.flex-wrap')).not.toBeNull()
    view.unmount()

    const measure = HTMLElement.prototype.getBoundingClientRect
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return this.dataset.slot === 'pane-header' ? DOMRect.fromRect({ width: 420, height: 32 }) : measure.call(this)
    })
    useStore.setState({ info: { ...serverInfo, features: ['logins'] } })
    open({ account_member_id: bob.id, requested_account_member_id: alice.id })
    await screen.findByRole('banner')
    await waitFor(() => expect(screen.getByRole('banner').textContent).not.toContain('Standard'))
    expect(screen.getByRole('banner').textContent).not.toContain('(fallback)')
  })

  it('names the fallback account once a run.account event moves the run', async () => {
    open({ account_member_id: alice.id })
    await act(() => applyEvent(useStore, {
      id: 'evt_1', seq: 1, time: '2026-08-14T11:00:00Z', workspace_id: workspace.id, run_id: 'run_1', actor_id: '',
      type: 'run.account',
      payload: { account_member_id: bob.id, previous_account_member_id: alice.id, requested_account_member_id: alice.id },
    }, api))
    await waitFor(() => expect(screen.getByRole('banner').textContent).toContain("On Bob's account (fallback)"))
  })

  it('names the login a run is on, and badges it when it is billed per use', async () => {
    open({ account_member_id: alice.id, account_login: 'lgn-console0001', account_login_name: 'console', account_login_per_use: true })
    await waitFor(() => expect(screen.getByRole('banner').textContent).toContain('On your account, login console'))
    expect(within(screen.getByRole('banner')).getByTitle('Billed per use to your account, login console').dataset.slot).toBe('badge')
  })

  it("keeps whose account and which login a teammate's session pays with in a wide header, before the mode drops", async () => {
    open({ account_member_id: bob.id, account_login: 'lgn-console0001', account_login_name: 'console', account_login_per_use: true })
    const banner = await screen.findByRole('banner')
    const line = await within(banner).findByText("On Bob's account, login console")
    // Outside the parts that wrap out of sight, so a long reason or a narrow row cannot hide it.
    expect(line.closest('.flex-wrap')).toBeNull()
    expect(line.title).toBe("On Bob's account, login console")
    const badge = within(banner).getByTitle("Billed per use to Bob's account, login console")
    expect(within(badge).getByText('Billed per use')).toBeDefined()
  })

  it('names who pays in the badge itself in a narrow tile, for a teammate and for the owner, and keeps every view', async () => {
    const measure = HTMLElement.prototype.getBoundingClientRect
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return this.dataset.slot === 'pane-header' ? DOMRect.fromRect({ width: 420, height: 32 }) : measure.call(this)
    })
    const viewNames = () => {
      const panels = within(screen.getByRole('banner')).getByRole('group', { name: 'Panels' })
      // The switches keep their width: the payer's badge never pushes a view out of sight.
      expect(panels.className).toContain('shrink-0')
      return offered()
    }
    const view = open({ account_member_id: bob.id, account_login: 'lgn-console0001', account_login_name: 'console', account_login_per_use: true })
    let badge = await within(screen.getByRole('banner')).findByTitle("Billed per use to Bob's account, login console")
    expect(within(badge).getByText("Per use / Bob's")).toBeDefined()
    expect(within(badge).getByText("Billed per use to Bob's account, login console").className).toContain('sr-only')
    expect(screen.queryByText("On Bob's account, login console")).toBeNull()
    expect(screen.getByRole('banner').textContent).not.toContain('Standard')
    const teammate = viewNames()
    view.unmount()

    open({ account_member_id: alice.id, account_login: 'lgn-console0001', account_login_name: 'console', account_login_per_use: true })
    badge = await within(screen.getByRole('banner')).findByTitle('Billed per use to your account, login console')
    expect(within(badge).getByText('Per use / yours')).toBeDefined()
    expect(viewNames()).toEqual(teammate)
    expect(teammate).toEqual(['Terminal', 'Chat', 'Details', 'Changes', 'Files', 'Browser'])
  })

  it('folds a login run\'s state to its mark with the row\'s words when a narrow row is still full, and keeps it for a screen reader', async () => {
    const measure = HTMLElement.prototype.getBoundingClientRect
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return this.dataset.slot === 'pane-header' ? DOMRect.fromRect({ width: 420, height: 32 }) : measure.call(this)
    })
    const header = (node: Element) => node instanceof HTMLElement && node.dataset.slot === 'pane-header'
    vi.spyOn(Element.prototype, 'clientWidth', 'get').mockImplementation(function (this: Element) { return header(this) ? 420 : 0 })
    // The row is 30px too wide until its words fold, which frees 50px.
    vi.spyOn(Element.prototype, 'scrollWidth', 'get').mockImplementation(function (this: Element) {
      return header(this) ? (this.className.includes('[data-fold=text]]:sr-only') ? 400 : 450) : 0
    })
    open({ account_member_id: bob.id, account_login: 'lgn-work0000001', account_login_name: 'work' })
    const banner = await screen.findByRole('banner')
    const label = within(banner).getByText('Working')
    await waitFor(() => expect(banner.className).toContain('[&_[data-fold=text]]:sr-only'))
    expect(banner.className).toContain('[&_[data-slot=state-badge]]:gap-0 [&_[data-slot=state-badge]]:px-0.75')
    expect(label.dataset.fold).toBe('text')
    expect(label.getAttribute('role')).toBe('status')
    expect(within(banner).getByText("Bob's login work").className).toContain('shrink-0')
    expect(current()).toBe('Terminal')
    expect(within(within(banner).getByRole('group', { name: 'Panels' })).getAllByRole('button')).toHaveLength(4)
  })

  it('folds the per-use badge to its coins last when a narrow row is still full, and keeps who pays for a screen reader', async () => {
    const measure = HTMLElement.prototype.getBoundingClientRect
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return this.dataset.slot === 'pane-header' ? DOMRect.fromRect({ width: 420, height: 32 }) : measure.call(this)
    })
    const header = (node: Element) => node instanceof HTMLElement && node.dataset.slot === 'pane-header'
    vi.spyOn(Element.prototype, 'clientWidth', 'get').mockImplementation(function (this: Element) { return header(this) ? 420 : 0 })
    // The row is 30px too wide until the badge drops its words.
    vi.spyOn(Element.prototype, 'scrollWidth', 'get').mockImplementation(function (this: Element) {
      return header(this) ? (this.textContent!.includes("Per use / Bob's") ? 450 : 400) : 0
    })
    open({ account_member_id: bob.id, account_login: 'lgn-console0001', account_login_name: 'console', account_login_per_use: true })
    const banner = await screen.findByRole('banner')
    const badge = await within(banner).findByTitle("Billed per use to Bob's account, login console")
    await waitFor(() => expect(badge.textContent).toBe("Billed per use to Bob's account, login console"))
    expect(within(badge).getByText("Billed per use to Bob's account, login console").className).toContain('sr-only')
    expect(within(banner).getByRole('group', { name: 'Panels' })).toBeDefined()
  })

  it('squeezes a run with no login and no per-use badge as before logins, in a narrow tile and with little room for the reason', async () => {
    let width = 420
    const measure = HTMLElement.prototype.getBoundingClientRect
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.dataset.slot === 'pane-header') return DOMRect.fromRect({ width, height: 32 })
      // The reason's room, under its 96px floor.
      if (this.className.includes('basis-0 flex-wrap')) return DOMRect.fromRect({ width: 80, height: 32 })
      return measure.call(this)
    })
    vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(function (this: HTMLElement) {
      return this.parentElement?.title.startsWith('Working') && this.previousElementSibling ? 54 : 0
    })
    let view = open()
    const banner = await screen.findByRole('banner')
    const label = within(banner).getByText('Working')
    await act(async () => {})
    expect(label.closest('[data-slot=state-badge]')!.className).toContain('shrink-0')
    view.unmount()

    width = 700
    view = open()
    await act(async () => {})
    expect(screen.getByRole('banner').textContent).not.toContain('Standard')
    view.unmount()

    open({ account_member_id: alice.id, account_login: 'lgn-work0000001', account_login_name: 'work' })
    await waitFor(() => expect(screen.getByRole('banner').textContent).toContain('On your account, login work'))
    expect(screen.getByRole('banner').textContent).toContain('Standard')
  })

  it("keeps a teammate's account and login in a narrow tile when the login is not billed per use", async () => {
    const measure = HTMLElement.prototype.getBoundingClientRect
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return this.dataset.slot === 'pane-header' ? DOMRect.fromRect({ width: 420, height: 32 }) : measure.call(this)
    })
    const view = open({ account_member_id: bob.id, account_login: 'lgn-work0000001', account_login_name: 'work' })
    const line = await within(screen.getByRole('banner')).findByText("Bob's login work")
    expect(line.title).toBe("On Bob's account, login work")
    expect(screen.getByRole('banner').textContent).not.toContain('Standard')
    view.unmount()

    open({ account_member_id: bob.id, requested_account_member_id: alice.id, account_login: 'lgn-work0000001', account_login_name: 'work' })
    const fallback = await within(screen.getByRole('banner')).findByText("Bob's login work (fallback)")
    expect(fallback.title).toBe("On Bob's account, login work (fallback)")
  })

  it('names a removed login by its id, as the activity line does', async () => {
    open({ account_member_id: alice.id, account_login: 'lgn-gone0000001' })
    await waitFor(() => expect(screen.getByRole('banner').textContent).toContain('On your account, login lgn-gone0000001'))
  })

  it("names a teammate's account by name", async () => {
    open({ account_member_id: bob.id, account_login: 'lgn-work0000001', account_login_name: 'work' })
    await waitFor(() => expect(screen.getByRole('banner').textContent).toContain("On Bob's account, login work"))
  })

  it("puts the member and the login a phone session pays with on a line of their own under the title", async () => {
    atViewport(360, { pointer: 'coarse' })
    open({ account_member_id: alice.id, account_login: 'lgn-console0001', account_login_name: 'console', account_login_per_use: true })
    const line = (await screen.findByText(/^On your account, login console/)).closest('p')!
    expect(line.className).not.toContain('truncate')
    expect(within(line).getByTitle('Billed per use to your account, login console').dataset.slot).toBe('badge')
    expect(screen.getByRole('banner').textContent).not.toContain('console')
  })

  it('names and badges a default login billed per use, on a wide header and on a phone', async () => {
    const view = open({ account_member_id: alice.id, account_login_per_use: true })
    await waitFor(() => expect(screen.getByRole('banner').textContent).toContain('On your account, login default'))
    expect(within(screen.getByRole('banner')).getByTitle('Billed per use to your account').dataset.slot).toBe('badge')
    view.unmount()

    atViewport(360, { pointer: 'coarse' })
    open({ account_member_id: alice.id, account_login_per_use: true })
    const line = (await screen.findByText(/^On your account, login default/)).closest('p')!
    expect(within(line).getByTitle('Billed per use to your account').dataset.slot).toBe('badge')
  })

  it('adds no phone account line for a fallback from a server without logins, as before them', async () => {
    atViewport(360, { pointer: 'coarse' })
    const view = open({ account_member_id: bob.id, requested_account_member_id: alice.id })
    await screen.findByRole('banner')
    expect(screen.queryByText(/account \(fallback\)/)).toBeNull()
    view.unmount()

    useStore.setState({ info: { ...serverInfo, features: ['logins'] } })
    open({ account_member_id: bob.id, requested_account_member_id: alice.id })
    expect((await screen.findByText("On Bob's account (fallback)")).tagName).toBe('P')
  })

  it('keeps the login a run.account event set over a run snapshot read before it', async () => {
    open({ account_member_id: alice.id, status_seq: 4 })
    act(() => useStore.getState().applyRunAccount('run_1', { account_member_id: alice.id, previous_account_member_id: alice.id, login: 'lgn-console0001', login_name: 'console', per_use: true }))
    act(() => useStore.getState().upsertRun(run({ account_member_id: alice.id, status_seq: 4 })))
    expect(screen.getByRole('banner').textContent).toContain('On your account, login console')
    expect(within(screen.getByRole('banner')).getByText('Billed per use')).toBeDefined()

    act(() => useStore.getState().upsertRun(run({ account_member_id: alice.id, status_seq: 5 })))
    expect(screen.getByRole('banner').textContent).not.toContain('login console')
  })

  it('names the login a run.account event moves the run to', async () => {
    open({ account_member_id: alice.id })
    await act(() => applyEvent(useStore, {
      id: 'evt_2', seq: 2, time: '2026-08-14T11:00:00Z', workspace_id: workspace.id, run_id: 'run_1', actor_id: '',
      type: 'run.account',
      payload: { account_member_id: alice.id, previous_account_member_id: alice.id, login: 'lgn-work0000001', previous_login: '', login_name: 'work', previous_login_name: '' },
    }, api))
    await waitFor(() => expect(screen.getByRole('banner').textContent).toContain('On your account, login work'))
    expect(screen.getByRole('banner').textContent).not.toContain('Billed per use')
  })

  it('keeps the state time on the state line when no reason shows, and on the session tab', async () => {
    open({ paused: true })
    await waitFor(() => expect(within(screen.getByRole('banner')).getByTitle(/^Paused since /)).toBeDefined())
    expect(within(screen.getByRole('tab', { name: /rewrite the checkout flow/ })).getByTitle(/ Paused since /)).toBeDefined()
  })

  it('keeps the model and effort out of the state line and in the agent tooltip', async () => {
    open({ model: 'opus', effort: 'high' })
    await waitFor(() => expect(screen.getByTitle('Claude Code / Standard / opus / high')).toBeDefined())
    expect(screen.getByRole('banner').textContent).not.toMatch(/opus|high/)
  })

  it('keeps the agent terminal attached while other views are shown', () => {
    const view = open()
    attached()
    const socket = StubSocket.last()
    view.rerender(rerouted('session'))
    view.rerender(rerouted('changes'))
    view.rerender(rerouted('terminal'))
    expect(StubSocket.opened).toHaveLength(1)
    expect(socket.closed).toBe(false)
    expect(useStore.getState().runViewMemory.run_1).toBe('terminal')
  })

  it('remembers a phone tab selection when reopening a session', () => {
    atViewport(390, { pointer: 'coarse' })
    const View = lookupRoute('run')!
    const Routed = () => <View params={useStore((s) => s.route.params)} />
    useStore.getState().upsertRun(run())
    useStore.setState({ route: { name: 'run', params: { runId: 'run_1' } } })
    const view = render(<Routed />)
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'Changes' }))
    expect(useStore.getState().runViewMemory.run_1).toBe('changes')
    view.unmount()
    useStore.setState({ route: { name: 'run', params: { runId: 'run_1' } } })
    render(<Routed />)
    expect(screen.getByRole('tab', { name: 'Changes' }).getAttribute('aria-selected')).toBe('true')
  })

  it('keeps the chosen view across a mode switch while the session still has it', () => {
    const View = lookupRoute('run')!
    useStore.setState({ runViewMemory: { run_1: 'changes' } })
    const view = open({ mode: 'tui' })
    expect(useStore.getState().shownRunView).toEqual({ runId: 'run_1', view: 'changes' })
    act(() => useStore.getState().upsertRun(run({ mode: 'acp', acp: true })))
    expect(useStore.getState().shownRunView).toEqual({ runId: 'run_1', view: 'changes' })

    view.rerender(rerouted('trace'))
    act(() => useStore.getState().upsertRun(run({ mode: 'tui', acp: false })))
    useStore.setState({ route: { name: 'run', params: { runId: 'run_1' } } })
    view.rerender(<View params={{ runId: 'run_1' }} />)
    expect(useStore.getState().runViewMemory.run_1).toBe('trace')
    expect(useStore.getState().shownRunView).toEqual({ runId: 'run_1', view: 'terminal' })
  })

  it('asks for control only once the owner shows the agent terminal', () => {
    const view = open({}, 'session')
    attached()
    const socket = StubSocket.last()
    expect(socket.frames()[0]).not.toMatchObject({ write: true })
    view.rerender(rerouted('changes'))
    expect(socket.frames()).toHaveLength(1)
    view.rerender(rerouted('terminal'))
    expect(socket.frames().at(-1)).toMatchObject({ type: 'control', write: true })
  })

  it('opens an Enhanced run on Session and never attaches an agent terminal', async () => {
    wide()
    open({ mode: 'acp' })
    expect(current()).toBe('Chat')
    fireEvent.click(panelSwitch('Terminal'))
    expect(await within(screen.getByRole('region', { name: 'Terminal' })).findByText('No agent terminal')).toBeDefined()
    expect(StubSocket.opened).toHaveLength(0)
  })

  it('reads agent.list once across run opens', async () => {
    vi.mocked(api.agentList).mockClear()
    open().unmount()
    await waitFor(() => expect(useStore.getState().agentList).not.toBeNull())
    open()
    expect(api.agentList).toHaveBeenCalledTimes(1)
  })

  it.each([
    ['the More button', () => fireEvent.pointerDown(screen.getByRole('button', { name: 'More' }), { button: 0, ctrlKey: false })],
    ['a right-click on Chat', () => fireEvent.contextMenu(screen.getByRole('tabpanel', { name: 'Chat' }), { clientX: 200, clientY: 300 })],
  ])('puts the cursor in the note field from Leave a comment in %s', async (_, openMenu) => {
    xterm.enabled = false
    open({ mode: 'acp' })
    openMenu()
    await userEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: 'Leave a comment…' }))
    // The closing menu restores focus a task later; let it try.
    await act(() => new Promise((resolve) => setTimeout(resolve, 50)))
    expect(document.activeElement).toBe(screen.getByRole('textbox', { name: 'Add a note' }))
  })

  it('unfolds Notes for Leave a comment and remembers it open', async () => {
    xterm.enabled = false
    useStore.setState({ detailsOpen: true, detailsFolded: { 'details-notes': true, 'details-context': true } })
    open({ mode: 'acp' })
    expect(screen.queryByRole('textbox', { name: 'Add a note' })).toBeNull()
    fireEvent.pointerDown(screen.getByRole('button', { name: 'More' }), { button: 0, ctrlKey: false })
    await userEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: 'Leave a comment…' }))
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('textbox', { name: 'Add a note' })))
    expect(useStore.getState().detailsFolded).toEqual({ 'details-context': true })
  })

  it('copies the session ID from More', async () => {
    xterm.enabled = false
    const writeText = vi.fn(async () => {})
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
    open({ mode: 'acp' })
    fireEvent.pointerDown(screen.getByRole('button', { name: 'More' }), { button: 0, ctrlKey: false })
    await userEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: 'Copy session ID' }))
    expect(writeText).toHaveBeenCalledWith('run_1')
  })

  it('focuses the note field once, not on every later Details open', async () => {
    xterm.enabled = false
    open({ mode: 'acp' })
    fireEvent.pointerDown(screen.getByRole('button', { name: 'More' }), { button: 0, ctrlKey: false })
    await userEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: 'Leave a comment…' }))
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('textbox', { name: 'Add a note' })))
    await userEvent.click(screen.getByRole('button', { name: 'Details' }))
    await waitFor(() => expect(screen.queryByRole('textbox', { name: 'Add a note' })).toBeNull())
    await userEvent.click(screen.getByRole('button', { name: 'Details' }))
    await act(() => new Promise((resolve) => setTimeout(resolve, 50)))
    expect(document.activeElement).not.toBe(screen.getByRole('textbox', { name: 'Add a note' }))
  })

  it('leaves the browser menu alone over a link or selected text', () => {
    xterm.enabled = false
    open({ mode: 'acp' })
    const chat = screen.getByRole('tabpanel', { name: 'Chat' })
    const link = chat.appendChild(document.createElement('a'))
    expect(fireEvent.contextMenu(link)).toBe(true)
    const text = chat.appendChild(document.createElement('p'))
    text.textContent = 'agent output'
    window.getSelection()!.selectAllChildren(text)
    fireEvent.mouseDown(text, { button: 2 })
    expect(fireEvent.contextMenu(text)).toBe(true)
    expect(fireEvent.contextMenu(text)).toBe(true)
    expect(screen.queryByRole('menu')).toBeNull()
    window.getSelection()!.removeAllRanges()
  })

  it('keeps Changes mounted after a view switch so a Publish draft survives', () => {
    wide()
    const { rerender } = open({}, 'changes')
    const changes = document.querySelector('[role=group][aria-label=Changes]')
    expect(changes).not.toBeNull()
    rerender(rerouted('session'))
    expect(changes!.isConnected).toBe(true)
    expect(changes!.closest('[inert]')).toBeNull()
  })

  it('cycles the main views on ] and [, never a panel', () => {
    open()
    fireEvent.keyDown(window, { key: ']' })
    expect(useStore.getState().route.params.view).toBe('session')
    fireEvent.keyDown(window, { key: ']' })
    expect(useStore.getState().route.params.view).toBe('terminal')
    fireEvent.keyDown(window, { key: '[' })
    expect(useStore.getState().route.params.view).toBe('session')
  })

  it('cycles every view on [ on a phone', () => {
    atViewport(390, { pointer: 'coarse' })
    follow({}, 'session')
    fireEvent.keyDown(window, { key: '[' })
    expect(useStore.getState().route.params.view).toBe('browser')
  })

  it('opens a panel from its switch beside the view, and closes it from the switch or its own Close', () => {
    wide()
    follow({ mode: 'acp', acp: true })
    expect(panelSwitch('Changes').getAttribute('aria-pressed')).toBe('false')
    expect(screen.queryByRole('region', { name: 'Changes' })).toBeNull()

    fireEvent.click(panelSwitch('Changes'))
    expect(useStore.getState().route.params).toEqual({ runId: 'run_1', view: 'changes', main: 'session' })
    expect(panelSwitch('Changes').getAttribute('aria-pressed')).toBe('true')
    expect(within(screen.getByRole('region', { name: 'Changes' })).getByRole('group', { name: 'Changes' })).toBeDefined()
    expect(current()).toBe('Chat')
    expect(screen.getByRole('tabpanel', { name: 'Chat' })).toBeDefined()

    fireEvent.click(panelSwitch('Files'))
    expect(screen.getAllByRole('region', { name: /^(Changes|Files)$/ }).map((panel) => panel.getAttribute('aria-label'))).toEqual(['Changes', 'Files'])

    // A closed Changes or Files stays mounted, inert, so what it holds is there when it opens again.
    const changes = screen.getByRole('region', { name: 'Changes' })
    fireEvent.click(panelSwitch('Changes'))
    expect(panelSwitch('Changes').getAttribute('aria-pressed')).toBe('false')
    expect(changes.hasAttribute('inert')).toBe(true)
    expect(useStore.getState().route.params.view).not.toBe('changes')
    fireEvent.click(screen.getByRole('button', { name: 'Close Files' }))
    expect(screen.getByRole('region', { name: 'Files' }).hasAttribute('inert')).toBe(true)
    expect(panelSwitch('Files').getAttribute('aria-pressed')).toBe('false')

    fireEvent.click(panelSwitch('Changes'))
    expect(screen.getByRole('region', { name: 'Changes' })).toBe(changes)
    expect(changes.closest('[inert]')).toBeNull()
  })

  it('steps back out of an expanded panel with Escape, one layer a press, and stays on the session', () => {
    wide()
    follow({ mode: 'acp', acp: true })
    fireEvent.click(panelSwitch('Changes'))
    fireEvent.click(screen.getByRole('button', { name: 'Expand Changes' }))
    fireEvent.click(screen.getByRole('button', { name: 'Chat', pressed: false }))
    expect(screen.getByRole('button', { name: 'Hide chat' })).toBeDefined()
    fireEvent.keyDown(document.body, { key: 'Escape' })
    expect(screen.queryByRole('button', { name: 'Hide chat' })).toBeNull()
    expect(screen.getByRole('button', { name: /^Back to layout/ })).toBeDefined()
    fireEvent.keyDown(document.body, { key: 'Escape' })
    expect(screen.queryByRole('button', { name: /^Back to layout/ })).toBeNull()
    expect(screen.getByRole('button', { name: 'Expand Changes' })).toBeDefined()
    expect(useStore.getState().route.name).toBe('run')
  })

  it('shows the access badges at the end of the chat card\'s head, and in the toolbar while an expanded panel hides the chat', () => {
    wide()
    useStore.setState({ info: { ...serverInfo, features: ['auto-allow'] } })
    follow({ mode: 'acp', acp: true, permission: 'root', auto_allow: { from: 'session', set_by: alice.id, set_at: '2026-12-01T10:00:00Z', source: 'card', client: 'dashboard' } })
    const head = within(screen.getByRole('tablist', { name: 'Main view' }).parentElement!)
    const toolbar = () => within(document.querySelector<HTMLElement>('[data-slot=pane-header]')!)
    expect(head.getByText('Root access').closest('[data-slot=badge]')!.getAttribute('data-tone')).toBe('warning')
    expect(head.getByText('Always allow on')).toBeDefined()
    expect(toolbar().queryByText('Root access')).toBeNull()
    expect(toolbar().queryByText('Always allow on')).toBeNull()
    fireEvent.click(panelSwitch('Changes'))
    fireEvent.click(screen.getByRole('button', { name: 'Expand Changes' }))
    expect(toolbar().getByText('Root access')).toBeDefined()
    expect(toolbar().getByText('Always allow on')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Chat', pressed: false }))
    expect(toolbar().queryByText('Root access')).toBeNull()
  })

  it('shows the access badges at the end of a phone\'s tab row', () => {
    atViewport(390, { pointer: 'coarse' })
    xterm.enabled = false
    follow({ permission: 'isolated' })
    const row = within(screen.getByRole('tablist', { name: 'Session views' }).closest<HTMLElement>('[data-slot=fade-strip]')!.parentElement!)
    expect(row.getByText('Isolated').closest('[data-slot=badge]')!.getAttribute('data-tone')).toBe('neutral')
  })

  it('keeps the keyboard on the panel head as Expand, Back to layout and Hide chat take each other\'s place', () => {
    wide()
    follow({ mode: 'acp', acp: true })
    fireEvent.click(panelSwitch('Changes'))
    const press = (button: HTMLElement) => {
      button.focus()
      fireEvent.click(button)
    }
    press(screen.getByRole('button', { name: 'Expand Changes' }))
    expect(document.activeElement).toBe(screen.getByRole('button', { name: /^Back to layout/ }))
    press(screen.getByRole('button', { name: /^Back to layout/ }))
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Expand Changes' }))
    press(screen.getByRole('button', { name: 'Expand Changes' }))
    fireEvent.click(screen.getByRole('button', { name: 'Chat', pressed: false }))
    press(screen.getByRole('button', { name: 'Hide chat' }))
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Chat', pressed: false }))
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Expand Changes' }))
  })

  it('reads the sandbox meters only while Chat or Details shows, not behind an expanded panel', async () => {
    wide()
    const reads: AbortSignal[] = []
    vi.spyOn(api, 'systemStats').mockImplementation((_, signal) => {
      reads.push(signal!)
      return new Promise(() => {})
    })
    useStore.setState({ connection: 'live' })
    follow({ mode: 'acp', acp: true, sandbox: { state: 'awake' } })
    await waitFor(() => expect(reads).toHaveLength(1))
    fireEvent.click(panelSwitch('Changes'))
    fireEvent.click(screen.getByRole('button', { name: 'Expand Changes' }))
    expect(reads.map((signal) => signal.aborted)).toEqual([true])

    fireEvent.click(screen.getByRole('button', { name: /^Back to layout/ }))
    await waitFor(() => expect(reads).toHaveLength(2))
    fireEvent.click(panelSwitch('Details'))
    fireEvent.click(screen.getByRole('button', { name: 'Expand Changes' }))
    expect(reads.map((signal) => signal.aborted)).toEqual([true, true])

    fireEvent.click(screen.getByRole('button', { name: /^Back to layout/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Expand Details' }))
    await waitFor(() => expect(reads).toHaveLength(3))
    expect(reads[2]!.aborted).toBe(false)
    useStore.setState({ connection: 'connecting' })
  })

  it('leaves a panel expanded when Escape is for a field in it', async () => {
    wide()
    follow({ mode: 'acp', acp: true })
    fireEvent.click(panelSwitch('Details'))
    fireEvent.click(screen.getByRole('button', { name: 'Expand Details' }))
    const field = (await within(screen.getByRole('complementary', { name: 'Session details' })).findAllByRole('textbox'))[0]!
    fireEvent.keyDown(field, { key: 'Escape' })
    expect(screen.getByRole('button', { name: /^Back to layout/ })).toBeDefined()
  })

  it('opens a panel content asks for at what it asked for, full size, while another panel is expanded', () => {
    wide()
    useStore.setState({ diffs: { run_1: { ...initialDiff, snapshots: [diffSnapshot('2026-08-14T10:05:00Z', { files: [{ path: 'a.go', additions: 1, deletions: 0, status: 'added' }] })] } } })
    follow({ mode: 'acp', acp: true })
    fireEvent.click(panelSwitch('Details'))
    fireEvent.click(screen.getByRole('button', { name: 'Expand Details' }))
    fireEvent.click(screen.getByRole('button', { name: 'Chat', pressed: false }))
    fireEvent.click(within(document.querySelector<HTMLElement>('[data-slot=composer-tray]')!).getByRole('button', { name: 'Review' }))
    expect(useStore.getState().route.params).toEqual({ runId: 'run_1', view: 'changes', diff: 'current', main: 'session' })
    expect(within(screen.getByRole('region', { name: 'Changes' })).getByRole('button', { name: /^Back to layout/ })).toBeDefined()
  })

  it('brings the chat over an expanded panel when the keyboard asks for the composer', async () => {
    wide()
    follow({ mode: 'acp', acp: true })
    fireEvent.click(panelSwitch('Details'))
    fireEvent.click(screen.getByRole('button', { name: 'Expand Details' }))
    fireEvent.keyDown(screen.getByRole('button', { name: /^Back to layout/ }), { key: 'c' })
    const composer = screen.getByRole('combobox', { name: 'Message the agent' })
    expect(screen.getByRole('button', { name: 'Hide chat' })).toBeDefined()
    expect(composer.closest('[inert]')).toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(composer))
  })

  it('keeps a chip pressed above a side panel beside the workbench a panel drag, which opens the panel where it is dropped', () => {
    // The workbench ends 400px short of the toolbar, as it does with the Session tree open beside it.
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this.closest('[role=group][aria-label=Panels]')) return DOMRect.fromRect({ x: 1290, y: 10, width: 80, height: 20 })
      return DOMRect.fromRect({ width: this.matches('[data-bench-area]') ? 1000 : 1400, height: 800 })
    })
    follow({ mode: 'acp', acp: true })
    fireEvent.pointerDown(panelSwitch('Changes'), { button: 0, pointerType: 'mouse', clientX: 1300, clientY: 20 })
    fireEvent.pointerMove(window, { clientX: 1294, clientY: 20 })
    expect(useStore.getState().tileDrag).toBeNull()
    fireEvent.pointerMove(window, { clientX: 300, clientY: 400 })
    fireEvent.pointerUp(window, { clientX: 300, clientY: 400 })
    expect(useStore.getState().tileDrag).toBeNull()
    expect(panelSwitch('Changes').getAttribute('aria-pressed')).toBe('true')
    expect(screen.getByRole('region', { name: 'Changes' }).closest('[inert]')).toBeNull()
  })

  it("slides Changes in from Chat's changes bar as from its switch, at the review the bar asked for, and the bar gives way to it while it is open", () => {
    wide()
    useStore.setState({ diffs: { run_1: { ...initialDiff, snapshots: [diffSnapshot('2026-08-14T10:05:00Z', { files: [{ path: 'a.go', additions: 1, deletions: 0, status: 'added' }] })] } } })
    follow({ mode: 'acp', acp: true })
    const animate = vi.spyOn(Element.prototype, 'animate')
    fireEvent.click(within(document.querySelector<HTMLElement>('[data-slot=composer-tray]')!).getByRole('button', { name: 'Review' }))
    expect(useStore.getState().route.params).toEqual({ runId: 'run_1', view: 'changes', diff: 'current', main: 'session' })
    // It grows in from the workbench's right edge with its content showing.
    expect(animate.mock.contexts).not.toContain(screen.getByRole('region', { name: 'Changes' }).querySelector('[data-bench-body]'))
    const strip = within(document.querySelector<HTMLElement>('[data-slot=composer-tray]')!)
    expect(document.querySelector('[data-slot=changes-bar]')).toBeNull()
    expect(strip.queryByRole('button', { name: 'Review' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Close Changes' }))
    expect(document.querySelector('[data-slot=changes-bar]')).not.toBeNull()
    expect(strip.getByRole('button', { name: 'Review' })).toBeDefined()
  })

  it('switches the main view from the Main view tab and keeps the panels open', () => {
    wide()
    follow({ mode: 'acp', acp: true }, 'changes')
    expect(screen.getByRole('region', { name: 'Changes' })).toBeDefined()
    expect(current()).toBe('Chat')
    show('Trace')
    expect(useStore.getState().route.params).toEqual({ runId: 'run_1', view: 'trace' })
    expect(current()).toBe('Trace')
    expect(screen.getByRole('tree', { name: 'Trace' })).toBeDefined()
    expect(screen.getByRole('region', { name: 'Changes' })).toBeDefined()
    expect(panelSwitch('Changes').getAttribute('aria-pressed')).toBe('true')
    expect(useStore.getState().runViewMemory.run_1).toBe('trace')
  })

  it('opens a panel in the history entry of the view beside it, which keeps that view for Back, and Forward returns to the next view', async () => {
    wide()
    onTestFinished(bindRouteToUrl(useStore))
    follow({ mode: 'acp', acp: true }, 'session')
    const entries = window.history.length
    fireEvent.click(panelSwitch('Changes'))
    expect(window.location.search).toBe('?run=run_1&view=changes&main=session')
    expect(window.history.length).toBe(entries)
    show('Trace')
    expect(window.history.length).toBe(entries + 1)

    act(() => window.history.back())
    await waitFor(() => expect(current()).toBe('Chat'))
    expect(panelSwitch('Changes').getAttribute('aria-pressed')).toBe('true')
    act(() => window.history.forward())
    await waitFor(() => expect(current()).toBe('Trace'))
    expect(panelSwitch('Changes').getAttribute('aria-pressed')).toBe('true')
    expect(window.history.length).toBe(entries + 1)
  })

  it('opens a file link in the entry of the session on screen, so Back leaves the session', async () => {
    wide()
    useStore.setState({ route: { name: 'settings', params: {} } })
    onTestFinished(bindRouteToUrl(useStore))
    const { unmount } = follow({ mode: 'acp', acp: true }, 'session')
    const entries = window.history.length
    act(() => useStore.getState().navigate('run', { runId: 'run_1', view: 'files', file: 'src/app.ts', line: '3' }))
    expect(panelSwitch('Files').getAttribute('aria-pressed')).toBe('true')
    expect(window.location.search).toBe('?run=run_1&view=files&main=session')
    expect(window.history.length).toBe(entries)
    unmount()
    act(() => window.history.back())
    await waitFor(() => expect(useStore.getState().route).toEqual({ name: 'settings', params: {} }))
  })

  it("gives a link's file to the panel the route names, never to another panel open beside it", () => {
    wide()
    follow({ mode: 'acp', acp: true })
    fireEvent.click(panelSwitch('Files'))
    act(() => useStore.getState().navigate('run', { runId: 'run_1', view: 'changes', file: 'src/linked-from-chat.ts' }))
    expect(screen.getByRole('region', { name: 'Changes' })).toBeDefined()
    expect(useStore.getState().fileTabs.map((tab) => tab.path)).not.toContain('src/linked-from-chat.ts')
  })

  it('keeps the repo picked in the Changes panel while another panel opens beside it', () => {
    wide()
    const docs = { ...workspace, id: 'wsp_docs', name: 'docs-site' }
    useStore.setState({ workspaces: { [workspace.id]: workspace, [docs.id]: docs } })
    follow({
      mode: 'acp',
      acp: true,
      repos: [
        { workspace_id: workspace.id, name: workspace.name, path: '/workspace', branch: 'aether/run-1', primary: true },
        { workspace_id: docs.id, name: docs.name, path: '/repos/docs-site', branch: 'aether/run-1-docs', primary: false },
      ],
    }, 'changes')
    const docsTab = () => within(screen.getByRole('region', { name: 'Changes' })).getByRole('tab', { name: /docs-site/ })
    fireEvent.mouseDown(docsTab())
    expect(useStore.getState().route.params.repo).toBe(docs.id)
    fireEvent.click(panelSwitch('Files'))
    expect(docsTab().getAttribute('aria-selected')).toBe('true')
    const files = within(screen.getByRole('region', { name: 'Files' }))
    expect(files.getByRole('tab', { name: docs.name, selected: true })).toBeTruthy()
    fireEvent.mouseDown(files.getByRole('tab', { name: workspace.name }))
    expect(docsTab().getAttribute('aria-selected')).toBe('true')
    fireEvent.click(files.getByRole('button', { name: 'Close Files' }))
    fireEvent.click(panelSwitch('Files'))
    expect(within(screen.getByRole('region', { name: 'Files' })).getByRole('tab', { name: docs.name, selected: true })).toBeTruthy()
  })

  it('shows a panel in place on a phone after the window narrows with it open beside Chat', () => {
    wide()
    const resize = atViewport(1400)
    follow({ mode: 'acp', acp: true })
    fireEvent.click(panelSwitch('Changes'))
    resize(390)
    expect(useStore.getState().route.params.view).toBe('session')
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'Changes' }))
    expect(screen.getByRole('tab', { name: 'Changes' }).getAttribute('aria-selected')).toBe('true')
    expect(useStore.getState().route.params.view).toBe('changes')
  })

  /** Every box 640px wide but the workbench, which has what is left of it beside a floating assistant. */
  const benchBeside = (width: number) => vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    return DOMRect.fromRect({ width: this.matches('[data-bench-area]') ? width : 640, height: 800 })
  })

  it('covers all the room left of a floating assistant, and no more, rather than run past the tile', () => {
    // A 900px window less the 260px sidebar leaves 640px, over which a 400px assistant floats.
    atViewport(900)
    benchBeside(240)
    useStore.setState({ assistantStatus: assistantOn, assistantOpen: true, assistantWidth: 400, sidebarCollapsed: false, sidebarWidth: 260 })
    follow({ mode: 'acp', acp: true }, 'changes')
    const card = screen.getByRole('region', { name: 'Changes' })
    expect([card.parentElement!.style.getPropertyValue('--w'), (card.closest('[data-bench-area]')!.parentElement as HTMLElement).style.paddingRight]).toEqual(['240px', '400px'])
    expect(screen.queryByRole('separator', { name: 'Resize chat and panels' })).toBeNull()
    expect(document.querySelector('[role=tabpanel][aria-label="Chat"]')!.closest('[inert]')).not.toBeNull()
    expect(card.closest('[inert]')).toBeNull()
  })

  it('closes the panels covering Chat when Reply asks for the composer', () => {
    atViewport(900)
    benchBeside(240)
    useStore.setState({ assistantStatus: assistantOn, assistantOpen: true, assistantWidth: 400, sidebarCollapsed: false, sidebarWidth: 260 })
    follow({ mode: 'acp', acp: true }, 'changes')
    act(() => useStore.getState().navigate('run', { runId: 'run_1', view: 'session', focus: 'composer' }, { remember: false }))
    expect(screen.getByRole('region', { name: 'Changes' }).hasAttribute('inert')).toBe(true)
    const composer = screen.getByRole('combobox', { name: 'Message the agent' })
    expect(composer.closest('[inert]')).toBeNull()
    expect(document.activeElement).toBe(composer)
  })

  it('closes the panels covering Chat for a Reply that mounts the tile afresh', async () => {
    atViewport(900)
    benchBeside(240)
    useStore.setState({ assistantStatus: assistantOn, assistantOpen: true, assistantWidth: 400, sidebarCollapsed: false, sidebarWidth: 260 })
    follow({ mode: 'acp', acp: true }, 'changes').unmount()
    act(() => useStore.getState().navigate('run', { runId: 'run_1', view: 'session', focus: 'composer' }, { remember: false }))
    const View = lookupRoute('run')!
    render(<View params={useStore.getState().route.params} />)
    await waitFor(() => expect(screen.getByRole('region', { name: 'Changes' }).hasAttribute('inert')).toBe(true))
    expect(document.activeElement).toBe(screen.getByRole('combobox', { name: 'Message the agent' }))
  })

  it.each([
    ['a link', () => {
      const route = routeFromQuery(new URLSearchParams('run=run_1&message=m1&kind=steer_request'))
      useStore.getState().navigate(route.name, route.params)
    }],
    ['Needs you', () => openMention({ run_id: 'run_1', message_id: 'm1', kind: 'steer_request' })],
  ])('closes the panels covering Chat for a chat message opened from %s', async (_, opens) => {
    atViewport(900)
    benchBeside(240)
    useStore.setState({ messageLandings: {}, assistantStatus: assistantOn, assistantOpen: true, assistantWidth: 400, sidebarCollapsed: false, sidebarWidth: 260 })
    follow({ mode: 'acp', acp: true }, 'changes')
    expect(screen.getByRole('region', { name: 'Changes' }).hasAttribute('inert')).toBe(false)
    act(opens)
    await waitFor(() => expect(screen.getByRole('region', { name: 'Changes' }).hasAttribute('inert')).toBe(true))
    expect(screen.getByRole('combobox', { name: 'Message the agent' }).closest('[inert]')).toBeNull()
    expect(useStore.getState().route.params).toEqual({ runId: 'run_1', view: 'session' })
  })

  it('lets the chat be used over a covering panel that is expanded', () => {
    atViewport(900)
    benchBeside(240)
    useStore.setState({ assistantStatus: assistantOn, assistantOpen: true, assistantWidth: 400, sidebarCollapsed: false, sidebarWidth: 260 })
    follow({ mode: 'acp', acp: true }, 'changes')
    fireEvent.click(screen.getByRole('button', { name: 'Expand Changes' }))
    fireEvent.click(screen.getByRole('button', { name: 'Chat', pressed: false }))
    expect(screen.getByRole('combobox', { name: 'Message the agent' }).closest('[inert]')).toBeNull()
  })

  it('decides whether panels cover Chat from the width the tile has now, not the one it had when parked', async () => {
    // Only the frames' and their workbenches' own size observers report; the rest of the page keeps its sizes.
    const frames: (() => void)[] = []
    vi.stubGlobal('ResizeObserver', class {
      constructor(private readonly report: ResizeObserverCallback) {}
      observe(target: Element) {
        if (target.matches('.h-full.min-w-0.flex-col, [data-bench-area]')) frames.push(() => this.report([{ target, contentRect: DOMRect.fromRect({ width: 1400, height: 800 }) } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver))
      }
      unobserve() {}
      disconnect() {}
    })
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })
    atViewport(900)
    const rect = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(DOMRect.fromRect({ width: 640, height: 800 }))
    useStore.setState({ assistantStatus: assistantOn, assistantOpen: true, assistantWidth: 400, sidebarCollapsed: false, sidebarWidth: 260 })
    follow({ mode: 'acp', acp: true }, 'changes')
    // Reply maximizes a parked tile: it is laid out wider before its observer reports.
    rect.mockReturnValue(DOMRect.fromRect({ width: 1400, height: 800 }))
    act(() => useStore.getState().navigate('run', { runId: 'run_1', view: 'session', focus: 'composer' }, { remember: false }))
    act(() => frames.forEach((report) => report()))
    // The workbench commits a new size once it has held still for 120ms.
    await act(() => new Promise((resolve) => setTimeout(resolve, 150)))
    expect(screen.getByRole('region', { name: 'Changes' }).hasAttribute('inert')).toBe(false)
    expect(document.activeElement).toBe(screen.getByRole('combobox', { name: 'Message the agent' }))
  })

  it('marks no main view while panels cover it, and brings the one picked back into sight, the current one too', () => {
    atViewport(900)
    benchBeside(240)
    useStore.setState({ assistantStatus: assistantOn, assistantOpen: true, assistantWidth: 400, sidebarCollapsed: false, sidebarWidth: 260 })
    follow({ mode: 'acp', acp: true }, 'changes')
    expect(mainView().getAllByRole('tab').map((tab) => tab.getAttribute('aria-selected'))).toEqual(['false', 'false'])
    // The panels start under the chat card's head, which stays in reach.
    expect(screen.getByRole('region', { name: 'Changes' }).parentElement!.style.getPropertyValue('--y')).toBe('42px')
    expect(mainView().getByRole('tab', { name: 'Chat' }).closest('[inert]')).toBeNull()
    // Radix ignores a press on the tab its value names, Chat here, so the click alone uncovers.
    fireEvent.click(mainView().getByRole('tab', { name: 'Chat' }))
    expect(current()).toBe('Chat')
    expect(screen.getByRole('region', { name: 'Changes' }).hasAttribute('inert')).toBe(true)
    expect(document.querySelector('[role=tabpanel][aria-label="Chat"]')!.closest('[inert]')).toBeNull()
  })

  it('closes covering panels for a Reply once, so a panel opened after it stays open', () => {
    atViewport(900)
    benchBeside(240)
    useStore.setState({ assistantStatus: assistantOn, assistantOpen: true, assistantWidth: 400, sidebarCollapsed: false, sidebarWidth: 260 })
    follow({ mode: 'acp', acp: true, status: 'completed' }, 'changes')
    act(() => useStore.getState().navigate('run', { runId: 'run_1', view: 'session', focus: 'composer' }, { remember: false }))
    expect(screen.getByRole('region', { name: 'Changes' }).hasAttribute('inert')).toBe(true)
    act(() => useStore.getState().navigate('run', { runId: 'run_1', view: 'changes' }))
    expect(screen.getByRole('region', { name: 'Changes' }).hasAttribute('inert')).toBe(false)
  })

  // At 620px Changes lies over the chat card, head included; at 240px it covers the card under its head.
  it.each([[620, true], [240, false]])('shows the access badges in the toolbar only while panels lie over the end of the chat card\'s head (%ipx)', (width, toolbar) => {
    atViewport(900)
    benchBeside(width)
    useStore.setState({ info: { ...serverInfo, features: ['auto-allow'] }, assistantStatus: assistantOn, assistantOpen: true, assistantWidth: 400, sidebarCollapsed: false, sidebarWidth: 260 })
    follow({ mode: 'acp', acp: true, permission: 'root', auto_allow: { from: 'session', set_by: alice.id, set_at: '2026-12-01T10:00:00Z', source: 'card', client: 'dashboard' } }, 'changes')
    const bar = within(document.querySelector<HTMLElement>('[data-slot=pane-header]')!)
    expect([bar.queryByText('Root access') !== null, bar.queryByText('Always allow on') !== null]).toEqual([toolbar, toolbar])
    expect(within(screen.getByRole('tablist', { name: 'Main view' }).parentElement!).getByText('Root access')).toBeDefined()
  })
})

describe('the Trace view', () => {
  it('follows Session for an Enhanced run and mounts only while shown', () => {
    const view = open({ mode: 'acp', acp: true })
    expect(offered()).toEqual(['Chat', 'Trace', 'Details', 'Changes', 'Files', 'Terminal', 'Browser'])
    expect(screen.queryByRole('tree', { name: 'Trace' })).toBeNull()
    view.rerender(rerouted('trace'))
    expect(screen.getByRole('tree', { name: 'Trace' })).toBeDefined()
    expect(screen.getByText('Tool calls')).toBeDefined()
    view.rerender(rerouted('session'))
    expect(screen.queryByRole('tree', { name: 'Trace' })).toBeNull()
  })

  it('is not offered for a Standard run, even by URL', () => {
    open({}, 'trace')
    expect(offered()).not.toContain('Trace')
    expect(current()).toBe('Terminal')
  })
})

describe('the Files view', () => {
  it('sits between Changes and Browser, and stays for a finished run that still has its checkout', () => {
    const live = open()
    expect(offered()).toEqual(['Terminal', 'Chat', 'Details', 'Changes', 'Files', 'Browser'])
    live.unmount()
    open({ status: 'completed' })
    expect(offered()).toEqual(['Terminal', 'Chat', 'Details', 'Changes', 'Files'])
  })

  it('is not offered once the checkout is gone or by a gateway that cannot list files', () => {
    const merged = open({ status: 'merged' }, 'files')
    expect(offered()).not.toContain('Files')
    expect(current()).toBe('Terminal')
    merged.unmount()
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['run.list'], ws: ['events', 'attach'] } })
    open()
    expect(offered()).not.toContain('Files')
  })

  it('opens a file a link names without leaving the run, and keeps its editor open beside a view switch', async () => {
    wide()
    vi.mocked(api.filesRead).mockResolvedValue({ content: 'one\ntwo\n', truncated: false, binary: false, size: 8, revision: 'r1', writable: true })
    const view = open({}, 'session')
    const View = lookupRoute('run')!
    act(() => openInFiles('run_1', { path: 'notes.md', line: 2 }))
    view.rerender(<View params={useStore.getState().route.params} />)
    expect(panelSwitch('Files').getAttribute('aria-pressed')).toBe('true')
    expect(current()).toBe('Chat')
    const editor = await within(screen.getByRole('region', { name: 'Files' })).findByRole('textbox', { name: 'Edit notes.md' })
    await waitFor(() => expect(document.querySelector('.cm-marked-line')?.textContent).toBe('two'))

    view.rerender(rerouted('terminal'))
    expect(editor.isConnected).toBe(true)
    expect(editor.closest('[inert]')).toBeNull()
  })

  it('keeps the people on the session right after its state in the toolbar, whatever the view', () => {
    const view = open({ mode: 'acp', member_id: bob.id }, 'session')
    const row = screen.getByRole('banner')
    const presence = within(row).getByRole('group', { name: 'Multiplayer controls' })
    expect(presence.previousElementSibling!.matches('[data-slot=state-badge], [role=status], button')).toBe(true)
    view.rerender(rerouted('files'))
    expect(within(row).getByRole('group', { name: 'Multiplayer controls' })).toBeDefined()
    expect(row.className).toContain('h-(--toolbar-height)')
  })
})

describe('the Browser view', () => {
  it('is offered for every live run the gateway can serve it for, before any browser has started', () => {
    open()
    expect(panelSwitch('Browser')).toBeDefined()
    expect(api.devBrowserOpen).not.toHaveBeenCalled()
  })

  it('is not offered for a finished run or by a gateway without the browser', () => {
    const finished = open({ status: 'completed' })
    expect(offered()).not.toContain('Browser')
    finished.unmount()
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['run.list'], ws: ['events', 'attach'] } })
    open()
    expect(offered()).not.toContain('Browser')
  })

  it('keeps the session’s presence in the header row beside the Browser’s own toolbar', async () => {
    wide()
    const view = open({ mode: 'acp', member_id: bob.id }, 'session')
    const row = within(screen.getByRole('banner'))
    expect(await row.findByRole('group', { name: 'Multiplayer controls' })).toBeDefined()
    view.rerender(rerouted('browser'))
    expect(row.getByRole('group', { name: 'Multiplayer controls' })).toBeDefined()
    expect(within(screen.getByRole('region', { name: 'Browser' })).getByRole('toolbar', { name: 'Browser' })).toBeDefined()
  })

  it('takes a run-local terminal link, and leaves every other link alone', () => {
    const view = open()
    expect(openRunLink('run_1', 'https://example.com/docs')).toBe(false)
    expect(openRunLink('run_missing', 'http://localhost:3000/')).toBe(false)
    let taken = false
    act(() => { taken = openRunLink('run_1', 'http://localhost:3000/app') })
    expect(taken).toBe(true)
    expect(useStore.getState().route.params.view).toBe('browser')
    view.unmount()
    open({ status: 'completed' })
    expect(openRunLink('run_1', 'http://localhost:3000/app')).toBe(false)
  })

  it('shows the Browser for the address-bar shortcut from another view, but not from a terminal', () => {
    const view = open({ mode: 'acp' }, 'session')
    const inShell = document.createElement('div')
    inShell.className = 'xterm'
    inShell.tabIndex = 0
    document.body.append(inShell)
    const kept = new KeyboardEvent('keydown', { key: 'l', ctrlKey: true, bubbles: true, cancelable: true })
    act(() => { inShell.dispatchEvent(kept) })
    expect(kept.defaultPrevented).toBe(false)
    expect(useStore.getState().route.params.view).toBe('session')
    inShell.remove()

    const press = new KeyboardEvent('keydown', { key: 'l', ctrlKey: true, bubbles: true, cancelable: true })
    act(() => { document.body.dispatchEvent(press) })
    expect(press.defaultPrevented).toBe(true)
    expect(useStore.getState().route.params.view).toBe('browser')
    expect(useStore.getState().browserRequests).toEqual({ run_1: '' })
    view.unmount()
  })
})

async function openMore() {
  const trigger = screen.getByRole('button', { name: 'More' })
  trigger.focus()
  await userEvent.keyboard('{Enter}')
  return within(await screen.findByRole('menu'))
}

describe('switching the Enhanced agent from More', () => {
  const enhanced = { mode: 'acp', acp: true, account_login: 'default' }
  const destination = run({ ...enhanced, harness: 'codex' })
  const available = [
    agentInfo({ enhanced: 'adapter', enhanced_installed: true }),
    agentInfo({ name: 'codex', display_name: 'Codex', enhanced: 'native', enhanced_installed: true }),
    agentInfo({ name: 'standard', enhanced: 'none' }),
    agentInfo({ name: 'missing', enhanced: 'adapter', enhanced_installed: false }),
    agentInfo({ name: 'signed-out', enhanced: 'native', enhanced_installed: true, login_found: false }),
  ]
  beforeEach(() => {
    xterm.enabled = false
    useStore.setState({ info: { ...serverInfo, features: ['harness-switch'] }, acpSessions: {} })
    vi.mocked(api.runHarnessSwitch).mockClear()
  })

  async function chooseAgent() {
    const menu = await openMore()
    const item = menu.getByRole('menuitem', { name: 'Switch agent…' })
    expect(menu.getAllByRole('menuitem')[0]).toBe(item)
    fireEvent.click(item)
    return within(await screen.findByRole('dialog', { name: 'Switch agent' }))
  }

  it('offers only ready alternatives and switches with the lease and an explicitly requested brief', async () => {
    vi.mocked(api.agentList).mockResolvedValueOnce(available).mockResolvedValueOnce(available)
    vi.mocked(api.runHarnessSwitch).mockResolvedValueOnce(destination)
    open({ ...enhanced, controller_member_id: alice.id })
    const stream = ScriptedSession.last().open({ has_control: true, control_generation: 8 })
    const dialog = await chooseAgent()
    const list = await openSelect(dialog.getByRole('combobox', { name: 'New agent' }))
    expect(within(list).getAllByRole('option').map((option) => option.textContent)).toEqual(['Codex'])
    fireEvent.click(within(list).getByRole('option', { name: 'Codex' }))
    const brief = dialog.getByRole('checkbox', { name: 'Carry over context' })
    expect(brief.getAttribute('aria-checked')).toBe('false')
    fireEvent.click(brief)
    fireEvent.click(dialog.getByRole('button', { name: 'Switch agent' }))
    await waitFor(() => expect(api.runHarnessSwitch).toHaveBeenCalledWith('run_1', 'codex', true, {
      control_session_id: stream.header().control_session_id, control_generation: 8,
    }))
    await waitFor(() => expect(screen.getByRole('banner').textContent).toContain('Codex · Enhanced'))
  })

  it('defaults to no brief on a phone, needs no lease when free and shows a refusal without changing agents', async () => {
    atViewport(390, { pointer: 'coarse' })
    vi.mocked(api.agentList).mockResolvedValueOnce(available).mockResolvedValueOnce(available)
    vi.mocked(api.runHarnessSwitch).mockRejectedValueOnce(new Error('Codex could not open a conversation'))
    open(enhanced)
    ScriptedSession.last().open()
    const dialog = await chooseAgent()
    await pickOption(dialog.getByRole('combobox', { name: 'New agent' }), 'Codex')
    fireEvent.click(dialog.getByRole('button', { name: 'Switch agent' }))
    expect((await dialog.findByRole('alert')).textContent).toContain('Codex could not open a conversation')
    expect(api.runHarnessSwitch).toHaveBeenCalledWith('run_1', 'codex', false, undefined)
    expect(useStore.getState().runs.run_1?.harness).toBe('claude')
  })

  it('explains why an installed alternative needs a new VM instead of starting it', async () => {
    const agents = available.map((a) => ({ ...a, requires_new_vm: a.name === 'codex' }))
    vi.mocked(api.agentList).mockResolvedValueOnce(agents).mockResolvedValueOnce(agents)
    open(enhanced)
    ScriptedSession.last().open()
    const dialog = await chooseAgent()
    const list = await openSelect(dialog.getByRole('combobox', { name: 'New agent' }))
    expect(within(list).getByRole('option', { name: /Codex.*Needs a new VM/ }).getAttribute('aria-disabled')).toBe('true')
  })

  it('does not offer an unavailable server feature even through a wildcard gateway', async () => {
    useStore.setState({ info: serverInfo })
    open(enhanced)
    expect((await openMore()).queryByRole('menuitem', { name: /Switch agent/ })).toBeNull()
  })

  it.each<Partial<Run>>([
    { mode: 'tui', acp: false }, { mode: 'headless' }, { member_id: bob.id }, { account_member_id: bob.id },
    { account_login: 'lgn-work' }, { parent_run_id: 'parent' }, { permission: 'isolated' }, { status: 'completed' },
  ])('omits the switch for an ineligible session: %o', async (over) => {
    open({ ...enhanced, ...over })
    expect((await openMore()).queryByRole('menuitem', { name: /Switch agent/ })).toBeNull()
  })

  it('does not let the owner switch under another controller', async () => {
    open({ ...enhanced, controller_member_id: bob.id })
    const item = (await openMore()).getByRole('menuitem', { name: /Switch agent/ })
    expect(item.getAttribute('aria-disabled')).toBe('true')
    expect(item.textContent).toContain('Take control')
  })
})

describe('switching the mode from More', () => {
  const claude = (over = {}) => vi.mocked(api.agentList).mockResolvedValue([
    agentInfo({ display_name: 'Claude Code', switchable: true, enhanced_installed: true, ...over }),
  ])

  it('confirms what happens, then switches', async () => {
    claude()
    vi.mocked(api.runModeSwitch).mockResolvedValueOnce(run({ mode: 'acp', acp: true }))
    open()
    await waitFor(() => expect(useStore.getState().agentList).not.toBeNull())
    fireEvent.click((await openMore()).getByRole('menuitem', { name: 'Switch to Enhanced…' }))
    const dialog = within(await screen.findByRole('alertdialog'))
    expect(dialog.getByText(/restarts in Enhanced mode with the same conversation/)).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'Switch to Enhanced' }))
    await waitFor(() => expect(api.runModeSwitch).toHaveBeenCalledWith('run_1', 'acp', undefined))
  })

  it('names the missing adapter instead of failing', async () => {
    claude({ enhanced_installed: false })
    open()
    await waitFor(() => expect(useStore.getState().agentList).not.toBeNull())
    expect((await openMore()).getByRole('menuitem', { name: /Enhanced adapter not installed \/ Set up/ })).toBeDefined()
  })

  it('disables the item with the reason after an early refusal', async () => {
    claude()
    vi.mocked(api.runModeSwitch).mockRejectedValueOnce(new ApiError(200, 'run.mode.switch: scheduler: invalid session state transition: the agent has not reported its session yet', -32002, { reason: 'session_not_reported' }))
    open()
    await waitFor(() => expect(useStore.getState().agentList).not.toBeNull())
    fireEvent.click((await openMore()).getByRole('menuitem', { name: 'Switch to Enhanced…' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Switch to Enhanced' }))
    await waitFor(() => expect(api.runModeSwitch).toHaveBeenCalled())
    const item = (await openMore()).getByRole('menuitem', { name: /Available after the agent’s first turn/ })
    expect(item.getAttribute('aria-disabled')).toBe('true')
  })

  it('offers no switch for an agent that cannot move a running session', async () => {
    claude({ switchable: false })
    open()
    await waitFor(() => expect(useStore.getState().agentList).not.toBeNull())
    expect((await openMore()).queryByRole('menuitem', { name: /Switch to/ })).toBeNull()
  })
})

it('switches subscriptions from a Standard terminal using its control lease', async () => {
  useStore.setState({ info: { ...serverInfo, features: ['subscription-switch'] } })
  const choice = { account_member_id: alice.id, login: 'lgn-work', label: 'Alice (work)' }
  vi.mocked(api.runSubscriptionList).mockResolvedValueOnce([choice])
  vi.mocked(api.runSubscriptionSwitch).mockResolvedValueOnce(run({ account_login: choice.login, account_login_name: 'work' }))
  open({ mode: 'tui' }, 'terminal')
  await waitFor(() => expect(StubSocket.last()).toBeDefined())
  attached(true)

  const more = screen.getByRole('button', { name: 'More' })
  more.focus()
  await userEvent.keyboard('{Enter}')
  fireEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: 'Switch subscription…' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Switch subscription' }))
  const select = await dialog.findByRole('combobox', { name: 'New subscription' })
  await waitFor(() => expect(select.hasAttribute('disabled')).toBe(false))
  select.focus()
  await userEvent.keyboard('{Enter}')
  fireEvent.click(await screen.findByRole('option', { name: choice.label }))
  fireEvent.click(dialog.getByRole('button', { name: 'Switch subscription' }))

  await waitFor(() => expect(api.runSubscriptionSwitch).toHaveBeenCalledWith('run_1', choice, {
    control_session_id: expect.any(String),
    control_generation: 3,
  }))
  await waitFor(() => expect(document.activeElement).toBe(more))
})

it('lists a login the session cannot switch to, disabled, with the reason', async () => {
  useStore.setState({ info: { ...serverInfo, features: ['subscription-switch'] } })
  const refused = { account_member_id: alice.id, login: 'lgn-console', label: 'Alice (console)', refusal: 'the login is billed per use' }
  vi.mocked(api.runSubscriptionList).mockResolvedValueOnce([refused])
  open({ mode: 'tui' }, 'terminal')
  await waitFor(() => expect(StubSocket.last()).toBeDefined())
  attached(true)

  const more = screen.getByRole('button', { name: 'More' })
  more.focus()
  await userEvent.keyboard('{Enter}')
  fireEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: 'Switch subscription…' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Switch subscription' }))
  await dialog.findByText(/^No other subscription is available for this session\./)
  const select = dialog.getByRole('combobox', { name: 'New subscription' })
  select.focus()
  await userEvent.keyboard('{Enter}')
  const option = await screen.findByRole('option', { name: /Alice \(console\)/ })
  expect(option.getAttribute('aria-disabled')).toBe('true')
  expect(within(option).getByText(refused.refusal)).toBeTruthy()
})

describe('the header primary action', () => {
  it('sends a Standard permission to the terminal', () => {
    open({ status: 'needs-attention', pending_inputs: [{ id: 'in_1', session_id: 's', kind: 'permission' }] }, 'session')
    expect(screen.getByText('Permission: answer in the terminal')).toBeDefined()
    fireEvent.click(within(screen.getByRole('toolbar', { name: 'Session actions' })).getByRole('button', { name: 'Open terminal' }))
    expect(useStore.getState().route.params.view).toBe('terminal')
  })

  it('opens the terminal for a request without making it the view the session reopens on', () => {
    useStore.setState({ runViewMemory: { run_1: 'changes' } })
    open({ status: 'needs-attention', pending_inputs: [{ id: 'in_1', session_id: 's', kind: 'permission' }] }, 'session')
    fireEvent.click(within(screen.getByRole('toolbar', { name: 'Session actions' })).getByRole('button', { name: 'Open terminal' }))
    expect(useStore.getState().route.params.view).toBe('terminal')
    expect(useStore.getState().runViewMemory.run_1).toBe('changes')
  })

  it('replies from the header without making Session the view the session reopens on', () => {
    useStore.setState({ runViewMemory: { run_1: 'changes' } })
    open({ mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', reason: 'turn ended: refusal' }, 'changes')
    fireEvent.click(within(screen.getByRole('toolbar', { name: 'Session actions' })).getByRole('button', { name: 'Reply' }))
    expect(useStore.getState().route.params.view).toBe('session')
    expect(useStore.getState().runViewMemory.run_1).toBe('changes')
  })

  it('opens Chat for a conversation the agent did not restore only from a view that does not show it', () => {
    useStore.setState({ runViewMemory: { run_1: 'changes' } })
    const lost = 'open the agent conversation: restore conversation sess-1: Session not found'
    const waiting = { mode: 'acp', acp: true, status: 'needs-attention', state: 'disconnected', reason: `enhanced session failed: ${lost}`, conversation_error: lost } as const
    // A desktop opens Changes beside Chat.
    const desktop = open(waiting, 'changes')
    expect(within(screen.getByRole('toolbar', { name: 'Session actions' })).queryByRole('button', { name: 'Open chat' })).toBeNull()
    desktop.unmount()
    const trace = open(waiting, 'trace')
    fireEvent.click(within(screen.getByRole('toolbar', { name: 'Session actions' })).getByRole('button', { name: 'Open chat' }))
    expect(useStore.getState().route.params.view).toBe('session')
    expect(useStore.getState().runViewMemory.run_1).toBe('changes')
    trace.unmount()
    atViewport(390, { pointer: 'coarse' })
    open(waiting, 'changes')
    fireEvent.click(screen.getByRole('button', { name: 'Open chat' }))
    expect(useStore.getState().route.params.view).toBe('session')
  })

  it('allows a sudo command from the Details card it reveals', async () => {
    vi.mocked(api.runInputRespond).mockResolvedValue({ status: 'answered' })
    const title = 'Session as root in /workspace: apt-get install -y jq'
    open({ status: 'needs-attention', pending_inputs: [{ id: 'sudo-1', session_id: 'aether-sudo', kind: 'permission', title }] }, 'session')
    expect(screen.getByText('Permission requested')).toBeDefined()
    fireEvent.click(within(screen.getByRole('toolbar', { name: 'Session actions' })).getByRole('button', { name: 'Answer' }))
    const details = await screen.findByRole('complementary', { name: 'Session details' })
    const card = within(details).getByText(title).closest('[data-slot=request-card]') as HTMLElement
    // The title is the server's sentence around the command, so there is nothing to copy and run as it stands.
    expect(within(card).queryByRole('button', { name: 'Copy command' })).toBeNull()
    fireEvent.click(within(card).getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(api.runInputRespond).toHaveBeenCalledWith('run_1', 'sudo-1', 'allow-once'))
  })

  it('reviews an unseen failure on Changes', () => {
    open({ status: 'needs-attention', state: 'failed', outcome_unseen: true })
    fireEvent.click(within(screen.getByRole('toolbar', { name: 'Session actions' })).getByRole('button', { name: 'Review' }))
    expect(useStore.getState().route.params.view).toBe('changes')
  })

  it('answers a teammate question from the Details card it reveals', async () => {
    const question = roomMessage({ id: 'q_1', kind: 'question', actor_id: bob.id, body: 'keep the prefix?' })
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [question] })
    open({ unanswered_questions: 1 })
    fireEvent.click(await screen.findByRole('button', { name: 'Answer' }))
    const details = await screen.findByRole('complementary', { name: 'Session details' })
    const card = within(details).getByText('Bob asked').closest('[data-slot=request-card]') as HTMLElement
    await userEvent.type(within(card).getByRole('textbox'), 'yes, keep it')
    fireEvent.click(within(card).getByRole('button', { name: 'Reply' }))
    await waitFor(() => expect(api.runRoomPost).toHaveBeenCalledWith(expect.objectContaining({
      kind: 'reply', body: 'yes, keep it', correlation_id: 'q_1',
    })))
  })
})

describe('run details', () => {
  async function details() {
    const chip = screen.getByRole('button', { name: 'Details' })
    if (chip.getAttribute('aria-pressed') !== 'true') fireEvent.click(chip)
    return within(await screen.findByRole('complementary', { name: 'Session details' }))
  }

  it('resizes the chat and Details from the gap between them, by pointer and keys, and saves the layout', async () => {
    atViewport(1600)
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(DOMRect.fromRect({ width: 1600, height: 900 }))
    open()
    await details()
    const handle = screen.getByRole('separator', { name: 'Resize chat and panels' })
    expect(handle.getAttribute('aria-valuenow')).toBe(String(1600 - 480 - 8))
    fireEvent.keyDown(handle, { key: 'ArrowLeft' })
    expect(useStore.getState().runBench.side * 1600).toBeCloseTo(496)
    fireEvent.keyDown(handle, { key: 'ArrowLeft', shiftKey: true })
    expect(useStore.getState().runBench.side * 1600).toBeCloseTo(560)
    fireEvent.pointerDown(handle, { button: 0, clientX: 1000 })
    fireEvent.pointerMove(window, { clientX: 1100 })
    expect(useStore.getState().runBench.side * 1600).toBeCloseTo(560)
    fireEvent.pointerUp(window)
    expect(useStore.getState().runBench.side * 1600).toBeCloseTo(460)
    expect(JSON.parse(localStorage.getItem('aether.ui')!).state.runBench.columns).toEqual([['details']])
    // Home and End take the chat to the least and the most it can have.
    expect([handle.getAttribute('aria-valuemin'), handle.getAttribute('aria-valuemax')]).toEqual(['380', String(1600 - 300 - 8)])
    fireEvent.keyDown(handle, { key: 'Home' })
    expect(handle.getAttribute('aria-valuenow')).toBe('380')
    fireEvent.keyDown(handle, { key: 'End' })
    expect(handle.getAttribute('aria-valuenow')).toBe(String(1600 - 300 - 8))
  })

  it("opens Details only when asked where it does not fit beside the chat, and leaves the device's choice for wider windows alone", () => {
    useStore.setState({ detailsOpen: true })
    atViewport(800)
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(DOMRect.fromRect({ width: 534, height: 800 }))
    open()
    const chip = screen.getByRole('button', { name: 'Details' })
    expect(chip.getAttribute('aria-pressed')).toBe('false')
    fireEvent.click(chip)
    expect(chip.getAttribute('aria-pressed')).toBe('true')
    fireEvent.click(chip)
    expect(chip.getAttribute('aria-pressed')).toBe('false')
    expect(useStore.getState().detailsOpen).toBe(true)
  })

  describe('landing on a message', () => {
    function follows(search: string) {
      const View = lookupRoute('run')!
      const Routed = () => <View params={useStore((s) => s.route.params)} />
      useStore.getState().upsertRun(run())
      useStore.setState({ messageLandings: {}, route: { name: 'board', params: {} } })
      onTestFinished(bindRouteToUrl(useStore))
      act(() => useStore.getState().navigate('run', { runId: 'run_1' }))
      const entries = window.history.length
      const route = routeFromQuery(new URLSearchParams(search))
      act(() => useStore.getState().navigate(route.name, route.params))
      render(<Routed />)
      return () => window.history.length - entries
    }
    const details = () => screen.queryByRole('complementary', { name: 'Session details' })

    it('is read once from the address, opens Details for a note and leaves no step for Back', async () => {
      wide()
      const steps = follows('run=run_1&message=m1&kind=question')
      expect(useStore.getState().messageLandings).toEqual({ run_1: { messageID: 'm1', kind: 'question' } })
      expect(useStore.getState().route.params).toEqual({ runId: 'run_1' })
      expect(window.location.search).toBe('?run=run_1')
      expect(steps()).toBe(0)
      await waitFor(() => expect(details()).not.toBeNull())
      act(() => useStore.getState().landOnMessage('run_1', undefined))
      act(() => useStore.getState().setDetailsOpen(false))
      expect(useStore.getState().messageLandings.run_1).toBeUndefined()
      expect(details()).toBeNull()
    })

    it('keeps the message until the session loads, in a tab that names a view of its own', () => {
      wide()
      useStore.setState({ tiles: { root: { id: 't1', tabs: [{ id: 'tab_1', runId: 'run_1', view: 'session' }], active: 'tab_1' }, focused: 't1', maximized: false } })
      vi.mocked(api.runList).mockReturnValueOnce(new Promise(() => {}))
      const View = lookupRoute('run')!
      const Routed = () => <View params={useStore((s) => s.route.params)} />
      useStore.setState({ messageLandings: {}, route: { name: 'run', params: { runId: 'run_1', message: 'm1', kind: 'reply' } } })
      render(<Routed />)
      expect(useStore.getState().messageLandings).toEqual({})
      act(() => useStore.getState().upsertRun(run()))
      expect(useStore.getState().messageLandings).toEqual({ run_1: { messageID: 'm1', kind: 'reply' } })
      expect(useStore.getState().route.params).toEqual({ runId: 'run_1', view: 'session' })
    })

    it('lands on a chat message in Chat without Details', () => {
      wide()
      follows('run=run_1&view=session&message=m1&kind=steer_request')
      expect(useStore.getState().messageLandings).toEqual({ run_1: { messageID: 'm1', kind: 'steer_request' } })
      expect(window.location.search).toBe('?run=run_1&view=session')
      expect(current()).toBe('Chat')
      expect(details()).toBeNull()
    })

    it('opens the Details sheet on a phone', async () => {
      atViewport(390, { pointer: 'coarse' })
      follows('run=run_1&message=m1&kind=comment')
      expect(window.location.search).toBe('?run=run_1')
      expect(await screen.findByRole('dialog', { name: /details/i })).toBeDefined()
    })
  })

  describe('agent messages', () => {
    const mail = (n: number, over: { id?: string; body?: string; created_at?: string } = {}) => ({
      id: `msg_${n}`, workspace_id: workspace.id, from_run_id: n % 2 ? 'run_2' : 'run_1', to_run_id: n % 2 ? 'run_1' : 'run_2',
      kind: 'message' as const, body: `mail ${n}`, created_at: `2026-10-08T11:${String(n).padStart(2, '0')}:00Z`, ...over,
    })
    const scope = { kind: 'run', workspaceID: workspace.id, runID: 'run_1' } as const
    /** Whether the top of the list is on screen, as the browser would report it. */
    let listTop!: (inView: boolean) => void
    async function openList(page: Awaited<ReturnType<typeof api.coordMessagesList>>) {
      vi.stubGlobal('IntersectionObserver', class {
        constructor(callback: IntersectionObserverCallback) {
          listTop = (isIntersecting) => callback([{ isIntersecting } as IntersectionObserverEntry], this as unknown as IntersectionObserver)
        }
        observe() {}
        disconnect() {}
      })
      useStore.setState({ messageLists: {}, runMessages: {} })
      vi.mocked(api.coordMessagesList).mockResolvedValue(page)
      open()
      const section = within(await (await details()).findByRole('region', { name: 'Agent messages' }))
      return { section, bodies: () => section.getAllByRole('article').map((row) => row.querySelector('p')!.textContent) }
    }
    /** A re-read's newest page: the new mail and, as a real page would, mail the list already holds. */
    const newest = (...page: ReturnType<typeof mail>[]) => useStore.getState().setMessagePage(scope, [...page, mail(7)], 'before-7')
    const arrives = (...page: ReturnType<typeof mail>[]) => act(() => newest(...page))

    it('lists the newest five, then every page, newest first', async () => {
      const { section, bodies } = await openList({ messages: [7, 6, 5, 4, 3].map((n) => mail(n)), next_before: 'before-3' })
      expect(bodies()).toEqual(['mail 7', 'mail 6', 'mail 5', 'mail 4', 'mail 3'])
      expect(section.queryByRole('button', { name: 'Show older' })).toBeNull()
      fireEvent.click(section.getByRole('button', { name: 'Show all' }))

      const older = section.getByRole('button', { name: 'Show older' })
      expect(section.getByRole('list').compareDocumentPosition(older) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
      vi.mocked(api.coordMessagesList).mockResolvedValue({ messages: [mail(2), mail(1)] })
      fireEvent.click(older)
      await waitFor(() => expect(bodies()).toEqual(['mail 7', 'mail 6', 'mail 5', 'mail 4', 'mail 3', 'mail 2', 'mail 1']))
      expect(api.coordMessagesList).toHaveBeenLastCalledWith(expect.objectContaining({ run_id: 'run_1', before: 'before-3' }))
      expect(section.queryByRole('button', { name: 'Show older' })).toBeNull()
    })

    it('holds mail that arrives while the reader is down the list behind a cue, and shows it at the top', async () => {
      const { section, bodies } = await openList({ messages: [7, 6, 5, 4, 3, 2].map((n) => mail(n)), next_before: 'before-2' })
      const cue = () => section.queryByRole('button', { name: /new messages?$/ })
      const read = ['mail 7', 'mail 6', 'mail 5', 'mail 4', 'mail 3']
      expect(bodies()).toEqual(read)

      // The store holds mail 8 before the browser reports that the list's top left the view: it was never on screen.
      act(() => {
        newest(mail(8))
        listTop(false)
      })
      expect(bodies()).toEqual(read)
      expect(cue()?.textContent).toBe('1 new message')

      // Mail stamped before a message already listed arrived after it all the same.
      await arrives(mail(0, { id: 'msg_late', body: 'mail late', created_at: '2026-10-08T11:06:30Z' }))
      expect(bodies()).toEqual(read)
      expect(cue()?.textContent).toBe('2 new messages')

      // Older pages go below what is being read, so they do not wait.
      fireEvent.click(section.getByRole('button', { name: 'Show all' }))
      vi.mocked(api.coordMessagesList).mockResolvedValue({ messages: [mail(1)] })
      fireEvent.click(section.getByRole('button', { name: 'Show older' }))
      await waitFor(() => expect(bodies()).toEqual([...read, 'mail 2', 'mail 1']))
      expect(cue()?.textContent).toBe('2 new messages')

      const scrolled = vi.mocked(Element.prototype.scrollIntoView).mock.calls.length
      fireEvent.click(cue()!)
      expect(bodies().slice(0, 4)).toEqual(['mail 8', 'mail 7', 'mail late', 'mail 6'])
      expect(cue()).toBeNull()
      expect(document.activeElement).toBe(section.getByRole('list'))
      expect(Element.prototype.scrollIntoView).toHaveBeenCalledTimes(scrolled + 1)

      // Scrolling back to the top shows waiting mail without the cue.
      act(() => listTop(false))
      await arrives(mail(9))
      expect(cue()?.textContent).toBe('1 new message')
      act(() => listTop(true))
      expect(bodies()[0]).toBe('mail 9')
      expect(cue()).toBeNull()

      // At the top, mail shows at once.
      await arrives(mail(10))
      expect(bodies()[0]).toBe('mail 10')
      expect(cue()).toBeNull()
    })
  })

  it.each([['open', {}], ['folded', { 'details-messages': true as const }]])('shows a failed first read of agent messages with the server message and reads again on Retry, %s', async (_, detailsFolded) => {
    useStore.setState({ detailsFolded })
    let answer!: (page: { messages: [] }) => void
    vi.mocked(api.coordMessagesList)
      .mockRejectedValueOnce(new Error('coord.messages.list: server did not answer coord.messages.list within 1m0s'))
      .mockImplementationOnce(() => new Promise((resolve) => { answer = resolve }))
    open()
    const panel = await details()
    const section = await panel.findByRole('region', { name: 'Agent messages' })
    const alert = within(section).getByRole('alert')
    expect(within(alert).getByText('server did not answer coord.messages.list within 1m0s')).toBeDefined()
    const reads = vi.mocked(api.coordMessagesList).mock.calls.length
    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
    expect((await within(alert).findByRole('button', { name: 'Retrying…' }) as HTMLButtonElement).disabled).toBe(true)
    expect(api.coordMessagesList).toHaveBeenCalledTimes(reads + 1)
    await act(async () => answer({ messages: [] }))
    await waitFor(() => expect(panel.queryByRole('region', { name: 'Agent messages' })).toBeNull())
  })

  it.each([390, 1200])('opens the working branch from under the message box, copies it and leaves the sheet for Changes at %ipx', async (width) => {
    atViewport(width, { pointer: width === 390 ? 'coarse' : 'fine' })
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(DOMRect.fromRect({ width: Math.min(width, 720), height: 800 }))
    xterm.enabled = false
    const writeText = vi.fn(async () => {})
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
    useStore.setState({ detailsFolded: { 'details-branches': true, 'details-notes': true } })
    follow({ status: 'completed', sandbox: { state: 'none' }, working_branch: 'feat/share', base_branch: 'release' }, 'session')
    const tray = document.querySelector<HTMLElement>('[data-slot=composer-tray]')!
    fireEvent.click(within(tray).getByRole('button', { name: 'Branch details: feat/share' }))
    expect(document.querySelector('[data-slot=pane-header]')!.querySelector('[aria-label^="Branch details"]')).toBeNull()
    const panel = within(await screen.findByRole(width === 390 ? 'dialog' : 'complementary', { name: 'Session details' }))
    // The jump unfolds the section it lands on, and only that one.
    expect(useStore.getState().detailsFolded).toEqual({ 'details-notes': true })
    expect(panel.getByText('Base').nextElementSibling?.textContent).toBe('release')
    fireEvent.click(panel.getByRole('button', { name: 'Copy branch feat/share' }))
    expect(writeText).toHaveBeenCalledWith('feat/share')
    fireEvent.click(panel.getByRole('button', { name: 'Open changes' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Session details' })).toBeNull())
    if (width === 390) expect(screen.getByRole('tab', { name: /Changes/, selected: true })).toBeDefined()
    else expect(screen.getByRole('region', { name: 'Changes' })).toBeDefined()
  })

  it('puts Notes right under the facts, then what the session waits on, its branch, subsessions, mail and context', async () => {
    const refused = new Error('store is closed')
    vi.mocked(api.runChildren).mockRejectedValueOnce(refused)
    vi.mocked(api.coordMessagesList).mockRejectedValueOnce(refused)
    vi.mocked(api.knowledgeDelivery).mockRejectedValueOnce(refused)
    open({
      pending_inputs: [{ id: 'in_1', session_id: 's', kind: 'question' }],
      wait_conditions: [{ id: 'wait_1', revision: 1, spec: 'run:run_2:finished', kind: 'run_finished', run_id: 'run_2', state: 'pending', observed: {}, summary: '', consecutive_failures: 0, delivery_attempts: 0, expires_at: '2099-08-14T10:00:00Z', created_at: '2026-08-14T10:00:00Z' }],
    })
    const panel = await details()
    await waitFor(() => expect(panel.getAllByRole('region').map((section) => section.getAttribute('aria-label')))
      .toEqual(['Needs you', 'Details', 'Notes', 'Waiting until', 'Branch and pull requests', 'Subsessions', 'Agent messages', 'Context']))
  })

  it('lists what waits on the viewer, the notes and the run record', async () => {
    open({ pending_inputs: [{ id: 'in_1', session_id: 's', kind: 'question' }] })
    const panel = await details()
    expect(panel.getByRole('region', { name: 'Needs you' })).toBeDefined()
    expect(panel.getByText('The agent asks a question')).toBeDefined()
    expect(panel.getByText('Answer in the terminal.')).toBeDefined()
    expect(within(panel.getByRole('region', { name: 'Details' })).getByText('Owner')).toBeDefined()
    expect(within(panel.getByRole('region', { name: 'Branch and pull requests' })).getByText('aether/run-1-checkout')).toBeDefined()
  })

  it("shows the size of the session's own sandbox against its limit, not a container size the server lists", async () => {
    const gib = 1024 ** 3
    useStore.setState({ info: { ...serverInfo, disk: { ...serverInfo.disk!, containers: [{ owner_kind: 'run', owner_id: 'run_1', bytes: 9 * gib }] } } })
    // Opening Details can take over a second on a busy machine, and the age is read from the clock.
    vi.useFakeTimers({ toFake: ['Date'] })
    try {
      open({ sandbox: { state: 'awake', disk: { bytes: 3 * gib, limit_bytes: 32 * gib, parts: { data: 3 * gib }, measured_at: new Date().toISOString() } } })
      const facts = within((await details()).getByRole('region', { name: 'Details' }))
      expect(facts.getByText('Sandbox size').nextElementSibling?.textContent).toBe('3.0 GB of its 32.0 GB limitdata disk with /tmp 3.0 GBmeasured now')
    } finally {
      vi.useRealTimers()
    }
  })

  it('says once why a session an older server parked at its disk limit needs you, and puts Resume on that card on a phone, where the sheet covers the header', async () => {
    const reason = 'disk limit: 33.1 GB of 32.0 GB'
    const parked = { status: 'needs-attention', state: 'needs-you', reason, sandbox: { state: 'none', released_at: '2026-08-14T10:30:00Z' } } as const
    useStore.setState({ info: { ...serverInfo, features: ['sandbox'] } })
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [] })
    const card = (panel: ReturnType<typeof within>) => within(within(panel.getByRole('region', { name: 'Needs you' })).getByText(reason).closest('[data-slot=request-card]') as HTMLElement)
    const desktop = open(parked)
    let panel = await details()
    expect(within(panel.getByRole('region', { name: 'Details' })).queryByText('Last reason')).toBeNull()
    expect(card(panel).queryByRole('button', { name: 'Resume' }), "the header's Resume is in view").toBeNull()
    desktop.unmount()

    atViewport(390, { pointer: 'coarse' })
    open(parked)
    fireEvent.pointerDown(screen.getByRole('button', { name: 'More' }), { button: 0, ctrlKey: false })
    fireEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: 'Session details' }))
    panel = within(await screen.findByRole('dialog', { name: 'Session details' }))
    fireEvent.click(card(panel).getByRole('button', { name: 'Resume' }))
    await waitFor(() => expect(api.runResume).toHaveBeenCalledWith('run_1'))
  })

  it('shows no sandbox size while the session\'s end saves its work and removes the sandbox', async () => {
    const gib = 1024 ** 3
    open({ sandbox: { state: 'ending', step: 'Saving work', disk: { bytes: 33 * gib, limit_bytes: 32 * gib, parts: { data: 33 * gib }, measured_at: new Date().toISOString() } } })
    const facts = within((await details()).getByRole('region', { name: 'Details' }))
    expect(facts.getByText('Sandbox', { selector: 'dt' }).nextElementSibling?.textContent).toBe('Closing')
    expect(facts.queryByText('Sandbox size')).toBeNull()
  })

  it('lists a teammate question among the notes', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [roomMessage({ id: 'q_1', kind: 'question', actor_id: bob.id, body: 'which port?' })] })
    open()
    const panel = await details()
    const notes = within(panel.getByRole('region', { name: 'Notes' }))
    expect(await notes.findByText('which port?')).toBeDefined()
    expect(notes.getByText('question')).toBeDefined()
  })

  it('shows a needs-you condition without a request as one card with its action', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [] })
    open({ status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which port?' }, 'terminal')
    const panel = await details()
    const section = within(panel.getByRole('region', { name: 'Needs you' }))
    expect(section.queryByText('Nothing is waiting on you.')).toBeNull()
    expect(section.getByText('Agent asks: Which port?')).toBeDefined()
    fireEvent.click(section.getByRole('button', { name: 'Reply' }))
    expect(useStore.getState().route.params.view).toBe('session')
  })

  it('leaves checkout actions on the session instead of linking the tree to a missing Details card', async () => {
    open({ status: 'merged', sandbox: { state: 'none' }, publish_refusals: [{ branch: 'preview', outcome: 'checkout-kept', kept: true, head: '', size: 0, bound: 0, whole: true, note: '', error: 'a stash holds work' }] }, 'terminal')
    expect(screen.getByRole('button', { name: /^Checkout kept/ })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Session tree: Merged' }))
    const sheet = within(await screen.findByRole('dialog', { name: 'Session tree' }))
    expect(sheet.queryByRole('treeitem', { name: /Checkout kept/ })).toBeNull()
  })

  it('leads the workflow with the request that needs the viewer, and leaves the sheet for it', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [] })
    open({ status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which port?' }, 'terminal')
    fireEvent.click(screen.getByRole('button', { name: 'Session tree: Needs you' }))
    const sheet = within(await screen.findByRole('dialog', { name: 'Session tree' }))
    const request = sheet.getByRole('treeitem', { name: /^Agent asks: Which port\?, Needs you/ })
    expect(request.getAttribute('aria-level')).toBe('2')
    fireEvent.click(request)
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Session tree' })).toBeNull())
    expect(useStore.getState().route.params.view).toBe('session')
  })

  it('shows a conversation the agent did not restore as its card: the state, its error in code, and Open chat', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [] })
    const lost = 'open the agent conversation: restore conversation sess-1: Session not found'
    open({ mode: 'acp', acp: true, status: 'needs-attention', state: 'disconnected', reason: `enhanced session failed: ${lost}`, conversation_error: lost }, 'trace')
    const section = within((await details()).getByRole('region', { name: 'Needs you' }))
    const card = section.getByRole('group', { name: 'Conversation not restored' })
    expect(within(card).getByText(lost).classList.contains('font-code')).toBe(true)
    fireEvent.click(within(card).getByRole('button', { name: 'Open chat' }))
    expect(useStore.getState().route.params.view).toBe('session')
  })

  it("shows a Standard session whose agent is not running as its card: the state, why in plain words, and Resume, held while it runs", async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [] })
    vi.mocked(api.runResume).mockReturnValue(new Promise(() => {}))
    const exited = 'the agent exited with code 0'
    open({ mode: 'tui', status: 'needs-attention', state: 'waiting', reason: `agent not running: ${exited}`, conversation_error: exited, conversation_resumable: true }, 'trace')
    const section = within((await details()).getByRole('region', { name: 'Needs you' }))
    const card = section.getByRole('group', { name: 'Agent not running' })
    expect(within(card).getByText(exited).classList.contains('font-code')).toBe(false)
    const resume = within(card).getByRole('button', { name: 'Resume' })
    expect(section.queryByText(/Conversation not restored|Open chat/)).toBeNull()
    fireEvent.click(resume)
    expect(api.runResume).toHaveBeenCalledWith('run_1')
    await waitFor(() => expect(within(section.getByRole('group', { name: 'Agent not running' })).getByRole('button', { name: 'Resume' }).hasAttribute('disabled')).toBe(true))
    // The agent runs, which ends the start.
    act(() => useStore.getState().patchRun('run_1', { conversation_error: undefined, conversation_resumable: undefined }))
  })

  it('shows a Failed run that needs review as its card', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [] })
    open({ status: 'needs-attention', state: 'failed', reason: 'enhanced turn failed: EOF', outcome_unseen: true }, 'terminal')
    const section = within((await details()).getByRole('region', { name: 'Needs you' }))
    expect(section.queryByText('Nothing is waiting on you.')).toBeNull()
    expect(section.getByText('Turn failed: EOF')).toBeDefined()
    expect(section.getByRole('button', { name: 'Review' })).toBeDefined()
  })

  it('marks a teammate message their assistant sent', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [roomMessage({
      id: 'steer_1', kind: 'steer_request', state: 'queued', actor_id: bob.id, via: 'the Assistant', body: 'add a test',
      deliver_after: '2099-01-01T00:00:00Z',
    })] })
    open()
    const panel = await details()
    await waitFor(() => expect(panel.getByText('sent the agent a message', { exact: false })).toBeDefined())
    const title = panel.getByText('sent the agent a message', { exact: false })
    expect(panel.getByRole('group', { name: "Bob's Assistant sent the agent a message" })).toBeDefined()
    const together = within(title).getByText('Assistant', { selector: '[data-slot=badge]' }).parentElement!.closest('.whitespace-nowrap')
    expect(together?.textContent).toMatch(/^Bob/)
    expect(together?.textContent).not.toContain('sent')
    expect(within(title).getByText('Assistant', { selector: '[data-slot=badge]' })).toBeDefined()
  })

  it('marks a teammate question their assistant posted', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [roomMessage({
      id: 'q_1', kind: 'question', actor_id: bob.id, actor_display_name: 'Bob', via: 'the Assistant', body: 'which port?',
    })] })
    open()
    const panel = await details()
    await waitFor(() => expect(panel.getByRole('textbox', { name: 'Reply to Bob\'s Assistant' })).toBeDefined())
    const title = panel.getByText(/asked$/)
    expect(panel.getByRole('group', { name: "Bob's Assistant asked" })).toBeDefined()
    expect(within(title).getByText('Assistant', { selector: '[data-slot=badge]' })).toBeDefined()
  })

  it('labels a teammate question a connector posted with the connector, never the Assistant badge', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [roomMessage({
      id: 'q_1', kind: 'question', actor_id: bob.id, actor_display_name: 'Bob', via: 'The Assistant', body: 'which port?',
    })] })
    open()
    const panel = await details()
    await waitFor(() => expect(panel.getByRole('textbox', { name: 'Reply to Bob (The Assistant connector)' })).toBeDefined())
    expect(panel.getByText(/asked$/).textContent?.replace(/\s+/g, ' ')).toBe('Bob (The Assistant connector) asked')
    expect(panel.queryByText('Assistant', { selector: '[data-slot=badge]' })).toBeNull()
  })

  it('lets only the controller decide a teammate message, with its lease', async () => {
    const queued = roomMessage({
      id: 'steer_1', kind: 'steer_request', state: 'queued', actor_id: bob.id, body: 'add a test',
      deliver_after: '2099-01-01T00:00:00Z',
    })
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [queued] })
    open()
    let panel = await details()
    const card = () => panel.getByText('Bob sent the agent a message').closest('[data-slot=request-card]') as HTMLElement
    await waitFor(() => expect(card()).toBeTruthy())
    expect(within(card()).queryByRole('button', { name: 'Approve' })).toBeNull()
    expect(within(card()).getByRole('button', { name: 'Take control to decide' })).toBeDefined()

    fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
    attached(true)
    panel = await details()
    fireEvent.click(within(card()).getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(api.runRoomDecide).toHaveBeenCalledWith(expect.objectContaining({
      message_id: 'steer_1', decision: 'approve', control_generation: 3,
    })))
  })

  it('offers your queued message in Details only once this tab controls the session', async () => {
    const queued = roomMessage({ kind: 'steer_request', state: 'queued', body: 'Check the migration', deliver_after: '2099-01-01T00:00:00Z' })
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [queued] })
    vi.mocked(api.runRoomDecide).mockResolvedValueOnce({ message: { ...queued, state: 'denied' } })
    open({ member_id: bob.id, controller_member_id: alice.id })
    const panel = await details()
    expect(panel.queryByText(queued.body)).toBeNull()
    attached(true)
    const card = within(await panel.findByRole('group', { name: 'Your queued message' }))
    expect(card.getByText(queued.body)).toBeDefined()
    fireEvent.click(card.getByRole('button', { name: 'Deny' }))
    await waitFor(() => expect(panel.queryByText(queued.body)).toBeNull())
    expect(api.runRoomDecide).toHaveBeenCalledWith(expect.objectContaining({ message_id: queued.id, decision: 'deny', control_generation: 3 }))
  })

  it('lets the member in control type a held mail wake now or dismiss it, and keeps a refused one with its reason', async () => {
    const wake = roomMessage({
      id: 'wake_1', kind: 'steer_request', state: 'queued', via: 'agent mail', deliver_after: '2099-01-01T00:00:00Z',
      body: '2 unread messages from other agents. Cloudfield will type a line telling the agent to read its inbox. It waits while someone is typing in the terminal.',
    })
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [wake] })
    open({ controller_member_id: alice.id, harness: 'gemini' })
    fireEvent.click(await within(screen.getByRole('toolbar', { name: 'Session actions' })).findByRole('button', { name: 'Agent mail' }))
    const panel = within(await screen.findByRole('complementary', { name: 'Session details' }))
    const card = within(panel.getByText('Unread agent mail').closest('[data-slot=request-card]') as HTMLElement)
    const dismissal = 'Dismiss types nothing. The agent still finds this mail the next time it reads its inbox.'
    expect(card.getByRole('button', { name: 'Take control to decide' })).toBeDefined()
    expect(card.queryByText(dismissal)).toBeNull()
    attached(true)
    expect(card.getByText(wake.body)).toBeDefined()
    expect(card.getByText(/^Types in \d+s$/)).toBeDefined()
    expect(card.getByText(dismissal)).toBeDefined()

    const refusal = 'the line was not typed and stays queued: scheduler: typed wake held: the terminal may have text that was not sent; send it with Enter and the line is typed after that'
    vi.mocked(api.runRoomDecide).mockRejectedValueOnce(new Error(`run.room.decide: collab: ${refusal}`))
    fireEvent.click(card.getByRole('button', { name: 'Type it now' }))
    expect((await card.findByRole('alert')).textContent).toBe(refusal)
    expect(panel.getAllByRole('alert')).toHaveLength(1)

    fireEvent.click(card.getByRole('button', { name: 'Dismiss' }))
    await waitFor(() => expect(api.runRoomDecide).toHaveBeenCalledWith(expect.objectContaining({
      message_id: 'wake_1', decision: 'deny', control_generation: 3,
    })))
    expect(card.queryByRole('alert')).toBeNull()
  })

  async function waitingCards() {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [
      roomMessage({ id: 'q_1', kind: 'question', actor_id: bob.id, body: 'keep the prefix?' }),
      roomMessage({ id: 'steer_1', kind: 'steer_request', state: 'queued', actor_id: bob.id, body: 'add a test', deliver_after: '2099-01-01T00:00:00Z' }),
    ] })
    open()
    attached(true)
    const panel = await details()
    const card = (title: string) => within(panel.getByText(title).closest('[data-slot=request-card]') as HTMLElement)
    await waitFor(() => card('Bob asked'))
    return { panel, question: card('Bob asked'), steer: card('Bob sent the agent a message') }
  }
  const never = () => new Promise<never>(() => {})

  it('keeps Reply and a teammate message\'s Approve live while a note is sending', async () => {
    const post = heldPost()
    const { panel, question, steer } = await waitingCards()
    await userEvent.type(panel.getByRole('textbox', { name: 'Add a note' }), 'reviewing now{Enter}')
    await userEvent.type(question.getByRole('textbox'), 'yes')
    expect(question.getByRole('button', { name: 'Reply' })).toHaveProperty('disabled', false)
    expect(steer.getByRole('button', { name: 'Approve' })).toHaveProperty('disabled', false)
    await act(async () => post.resolve({ message: savedNote() }))
  })

  it('shows Replying… on the reply alone while it is sent', async () => {
    const { question, steer } = await waitingCards()
    vi.mocked(api.runRoomPost).mockImplementationOnce(never)
    await userEvent.type(question.getByRole('textbox'), 'yes')
    fireEvent.click(question.getByRole('button', { name: 'Reply' }))
    expect(question.getByRole('button', { name: 'Replying…' })).toHaveProperty('disabled', true)
    expect(steer.getByRole('button', { name: 'Approve' })).toHaveProperty('disabled', false)
  })

  it('shows why a teammate message was not approved on its card, not above Details', async () => {
    const { panel, steer } = await waitingCards()
    vi.mocked(api.runRoomDecide).mockRejectedValueOnce(new Error('run.room.decide: room message already resolved with a different outcome'))
    fireEvent.click(steer.getByRole('button', { name: 'Approve' }))
    expect((await steer.findByRole('alert')).textContent).toBe('room message already resolved with a different outcome')
    expect(panel.getAllByRole('alert')).toHaveLength(1)
  })

  it('shows Denying… on the pressed decision, then still waiting past the deadline with no Cancel', async () => {
    const { question, steer } = await waitingCards()
    vi.mocked(api.runRoomDecide).mockImplementationOnce(never)
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.click(steer.getByRole('button', { name: 'Deny' }))
      expect(steer.getByRole('button', { name: 'Denying…' })).toHaveProperty('disabled', true)
      expect(steer.getByRole('button', { name: 'Approve' })).toHaveProperty('disabled', true)
      fireEvent.change(question.getByRole('textbox'), { target: { value: 'yes' } })
      expect(question.getByRole('button', { name: 'Reply' })).toHaveProperty('disabled', false)
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      expect(steer.getByRole('button', { name: 'Still waiting for the server…' })).toHaveProperty('disabled', true)
      expect(steer.getByRole('button', { name: 'Approve' })).toHaveProperty('disabled', true)
      expect(steer.queryByRole('button', { name: 'Cancel' })).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  type Posted = { message: ReturnType<typeof roomMessage> }
  function heldPost() {
    const held = { resolve: (_: Posted) => {}, reject: (_: Error) => {} }
    vi.mocked(api.runRoomPost).mockImplementationOnce(() => new Promise<Posted>((resolve, reject) => Object.assign(held, { resolve, reject })))
    return held
  }
  const refusal = (text: string) => new ApiError(403, text, -32001)
  const savedNote = () => roomMessage({
    id: 'note_1', kind: 'comment', body: 'reviewing now', idempotency_key: vi.mocked(api.runRoomPost).mock.lastCall![0].idempotency_key,
  })

  it('shows a note at once as sending, then as saved once', async () => {
    const post = heldPost()
    open()
    const panel = await details()
    const box = panel.getByRole('textbox', { name: 'Add a note' })
    await userEvent.type(box, 'reviewing now{Enter}')
    const notes = within(panel.getByRole('region', { name: 'Notes' }))
    expect(box).toHaveProperty('value', '')
    expect(notes.getByText('reviewing now')).toBeDefined()
    expect(notes.getByText('Sending…')).toBeDefined()
    expect(api.runRoomPost).toHaveBeenCalledWith(expect.objectContaining({ kind: 'comment', body: 'reviewing now' }))
    await act(async () => post.resolve({ message: savedNote() }))
    expect(notes.getAllByText('reviewing now')).toHaveLength(1)
    expect(notes.queryByText('Sending…')).toBeNull()
  })

  it('takes a refused note back into the input and shows the server error', async () => {
    vi.mocked(api.runRoomPost).mockRejectedValueOnce(refusal('run.room.post: 403 forbidden: notes are closed on this session'))
    open()
    const panel = await details()
    const box = panel.getByRole('textbox', { name: 'Add a note' })
    await userEvent.type(box, 'reviewing now{Enter}')
    expect((await panel.findByRole('alert')).textContent).toContain('403 forbidden: notes are closed on this session')
    expect(box).toHaveProperty('value', 'reviewing now')
    expect(within(panel.getByRole('region', { name: 'Notes' })).getAllByText('reviewing now', { ignore: 'textarea' })).toHaveLength(1)
  })

  it('keeps a note refused while Details was closed, with its text and error', async () => {
    const post = heldPost()
    open()
    let panel = await details()
    await userEvent.type(panel.getByRole('textbox', { name: 'Add a note' }), 'reviewing now{Enter}')
    fireEvent.click(screen.getByRole('button', { name: 'Details' }))
    await waitFor(() => expect(screen.queryByRole('complementary', { name: 'Session details' })).toBeNull())
    await act(async () => post.reject(refusal('run.room.post: 403 forbidden: notes are closed on this session')))
    panel = await details()
    expect(panel.getByRole('alert').textContent).toContain('403 forbidden: notes are closed on this session')
    expect(panel.getByRole('textbox', { name: 'Add a note' })).toHaveProperty('value', 'reviewing now')
  })

  it('drops a note\'s refusal that arrives after another member signed in', async () => {
    xterm.enabled = false
    const post = heldPost()
    useStore.setState({ identityKey: 'alice' })
    open()
    const panel = await details()
    await userEvent.type(panel.getByRole('textbox', { name: 'Add a note' }), 'reviewing now{Enter}')
    expect(panel.getByText('reviewing now')).toBeDefined()
    act(() => {
      useStore.setState({ identityKey: 'bob' })
      useStore.getState().resetNotes()
    })
    expect((await details()).queryByText('reviewing now')).toBeNull()
    await act(async () => post.reject(refusal('run.room.post: 403 forbidden: notes are closed on this session')))
    expect(useStore.getState().failedNotes).toEqual({})
    expect(useStore.getState().noteKeys).toEqual({})
  })

  it('keeps the text of every refused note', async () => {
    const first = heldPost()
    const second = heldPost()
    open()
    const panel = await details()
    const box = panel.getByRole('textbox', { name: 'Add a note' })
    await userEvent.type(box, 'first note{Enter}')
    await userEvent.type(box, 'second note{Enter}')
    await userEvent.type(box, 'still typing')
    await act(async () => first.reject(refusal('403 forbidden: first')))
    await act(async () => second.reject(refusal('403 forbidden: second')))
    expect(panel.getAllByRole('alert')).toHaveLength(2)
    const notes = within(panel.getByRole('region', { name: 'Notes' }))
    expect(notes.getByText('first note')).toBeDefined()
    expect(notes.getByText('second note')).toBeDefined()
    expect(box).toHaveProperty('value', 'still typing')
  })

  it('keeps the key of a note whose post got no answer, so Add again does not post it twice', async () => {
    vi.mocked(api.runRoomPost).mockRejectedValueOnce(new TypeError('Failed to fetch'))
    const resent = heldPost()
    open()
    const panel = await details()
    const box = panel.getByRole('textbox', { name: 'Add a note' })
    await userEvent.type(box, 'reviewing now{Enter}')
    expect((await panel.findByRole('alert')).textContent).toContain('Failed to fetch')
    expect(panel.getByRole('button', { name: 'Retry' })).toBeDefined()
    expect(box).toHaveProperty('value', 'reviewing now')
    fireEvent.submit(box.closest('form')!)
    const [first, second] = vi.mocked(api.runRoomPost).mock.calls.slice(-2)
    expect(second![0].idempotency_key).toBe(first![0].idempotency_key)
    await act(async () => resent.resolve({ message: savedNote() }))
  })

  it('resends a refused note under its first key, since a refused post may still have been saved', async () => {
    vi.mocked(api.runRoomPost).mockRejectedValueOnce(refusal('run.room.post: publish: event bus closed'))
    const resent = heldPost()
    open()
    const panel = await details()
    const box = panel.getByRole('textbox', { name: 'Add a note' })
    await userEvent.type(box, 'reviewing now{Enter}')
    expect((await panel.findByRole('alert')).textContent).toContain('event bus closed')
    fireEvent.submit(box.closest('form')!)
    const [first, second] = vi.mocked(api.runRoomPost).mock.calls.slice(-2)
    expect(second![0].idempotency_key).toBe(first![0].idempotency_key)
    await act(async () => resent.resolve({ message: savedNote() }))
  })

  it('sends a note whose text names an Object property under a fresh string key', async () => {
    open()
    const panel = await details()
    const box = panel.getByRole('textbox', { name: 'Add a note' })
    await userEvent.type(box, 'reviewing now{Enter}')
    await userEvent.type(box, 'constructor{Enter}')
    expect(vi.mocked(api.runRoomPost).mock.lastCall![0].idempotency_key).toEqual(expect.any(String))
  })

  it('resends a dismissed unanswered note under its key, so its late answer shows once', async () => {
    const late = heldPost()
    const resent = heldPost()
    open()
    const panel = await details()
    const box = panel.getByRole('textbox', { name: 'Add a note' })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.change(box, { target: { value: 'reviewing now' } })
      fireEvent.submit(box.closest('form')!)
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
      fireEvent.click(within(panel.getByRole('region', { name: 'Notes' })).getByRole('button', { name: 'Dismiss' }))
      fireEvent.submit(box.closest('form')!)
      const [first, second] = vi.mocked(api.runRoomPost).mock.calls.slice(-2)
      expect(second![0].idempotency_key).toBe(first![0].idempotency_key)
      await act(async () => late.resolve({ message: savedNote() }))
      await act(async () => resent.resolve({ message: savedNote() }))
      expect(within(panel.getByRole('region', { name: 'Notes' })).getAllByText('reviewing now')).toHaveLength(1)
      expect(panel.queryByRole('alert')).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it('replaces an unanswered note\'s timeout with the refusal that comes later', async () => {
    const post = heldPost()
    open()
    const panel = await details()
    const box = panel.getByRole('textbox', { name: 'Add a note' })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.change(box, { target: { value: 'reviewing now' } })
      fireEvent.submit(box.closest('form')!)
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
      await act(async () => post.reject(refusal('run.room.post: 403 forbidden: notes are closed on this session')))
      expect(panel.getByRole('alert').textContent).toContain('403 forbidden: notes are closed on this session')
      expect(panel.queryByRole('button', { name: 'Retry' })).toBeNull()
      expect(box).toHaveProperty('value', 'reviewing now')
    } finally {
      vi.useRealTimers()
    }
  })

  it('keeps a note\'s key while a retry is unanswered, even once the first post is refused', async () => {
    const first = heldPost()
    heldPost()
    open()
    const panel = await details()
    const box = panel.getByRole('textbox', { name: 'Add a note' })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.change(box, { target: { value: 'reviewing now' } })
      fireEvent.submit(box.closest('form')!)
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
      fireEvent.click(panel.getByRole('button', { name: 'Retry' }))
      await act(async () => first.reject(refusal('run.room.post: 503 busy')))
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
      fireEvent.click(panel.getByRole('button', { name: 'Retry' }))
      const keys = vi.mocked(api.runRoomPost).mock.calls.slice(-3).map(([post]) => post.idempotency_key)
      expect(new Set(keys).size).toBe(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows no error for an unanswered note whose saved copy already arrived', async () => {
    heldPost()
    open()
    const panel = await details()
    const box = panel.getByRole('textbox', { name: 'Add a note' })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.change(box, { target: { value: 'reviewing now' } })
      fireEvent.submit(box.closest('form')!)
      act(() => useStore.getState().upsertRoomMessage(savedNote()))
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
      expect(panel.queryByRole('alert')).toBeNull()
      expect(within(panel.getByRole('region', { name: 'Notes' })).getAllByText('reviewing now')).toHaveLength(1)
      expect(box).toHaveProperty('value', '')
    } finally {
      vi.useRealTimers()
    }
  })

  it('reverts an unanswered note with Retry, then shows a late answer once without the error', async () => {
    const post = heldPost()
    open()
    const panel = await details()
    const box = panel.getByRole('textbox', { name: 'Add a note' })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.change(box, { target: { value: 'reviewing now' } })
      fireEvent.submit(box.closest('form')!)
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
      expect(panel.getByRole('alert').textContent).toContain('The server did not answer in 5 seconds.')
      expect(panel.getByRole('button', { name: 'Retry' })).toBeDefined()
      expect(box).toHaveProperty('value', 'reviewing now')
      const notes = within(panel.getByRole('region', { name: 'Notes' }))
      expect(notes.getAllByText('reviewing now', { ignore: 'textarea' })).toHaveLength(1)

      await act(async () => post.resolve({ message: savedNote() }))
      act(() => useStore.getState().upsertRoomMessage(savedNote()))
      const { idempotency_key: key } = savedNote()
      act(() => useStore.getState().upsertRoomMessage({ ...savedNote(), id: key! }))
      expect(notes.getAllByText('reviewing now')).toHaveLength(1)
      expect(panel.queryByRole('alert')).toBeNull()
      expect(box).toHaveProperty('value', '')
    } finally {
      vi.useRealTimers()
    }
  })

  it('keeps the server order of same-instant notes across a reconnect walk of several pages', async () => {
    const note = (id: string) => roomMessage({ id })
    const client = fakeApi({
      runRoomList: vi.fn()
        .mockResolvedValueOnce({ messages: [note('a')] })
        .mockResolvedValueOnce({ messages: [note('d'), note('c')], next_before: 'c' })
        .mockResolvedValueOnce({ messages: [note('b'), note('a')] }),
    })
    const { result } = renderHook(() => useRunRoom(run(), undefined, client))
    await waitFor(() => expect(useStore.getState().roomMessages.run_1).toHaveLength(1))
    await act(() => result.current.refresh())
    expect(useStore.getState().roomMessages.run_1.map((m) => m.id)).toEqual(['a', 'b', 'c', 'd'])
  })
})

describe('the session composer', () => {
  it('claims free Standard control on the first keyboard edit, not focus, and sends with the acknowledged lease', async () => {
    vi.mocked(api.runRoomPost).mockClear()
    useStore.setState({ info: { ...serverInfo, member: bob } })
    open({ controller_member_id: '' }, 'session')
    attached()
    const socket = StubSocket.last()
    const box = screen.getByRole('textbox', { name: 'Message the agent' })
    act(() => box.focus())
    expect(socket.frames()).toHaveLength(1)
    await userEvent.keyboard('review the tests{Enter}')
    expect(socket.frames().slice(1)).toEqual([{ type: 'control', write: true, request_id: 1 }])
    expect(api.runRoomPost).not.toHaveBeenCalled()
    act(() => socket.onmessage?.({ data: JSON.stringify({ type: 'control', request_id: 1, ok: true, has_control: true, control_generation: 6 }) }))
    await waitFor(() => expect(api.runRoomPost).toHaveBeenCalledWith(expect.objectContaining({
      body: 'review the tests', control_generation: 6, control_session_id: expect.any(String),
    })))
    expect(api.runRoomPost).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(box).toHaveProperty('value', ''))
  })

  it('does not turn a send into a suggestion when another member wins the Standard lease', async () => {
    vi.mocked(api.runRoomPost).mockClear()
    open({ member_id: bob.id, controller_member_id: '' }, 'session')
    attached()
    const socket = StubSocket.last()
    const box = screen.getByRole('textbox', { name: 'Message the agent' })
    fireEvent.click(box)
    expect(socket.frames().at(-1)).toEqual({ type: 'control', write: true, request_id: 1 })
    fireEvent.change(box, { target: { value: 'keep this draft' } })
    fireEvent.keyDown(box, { key: 'Enter' })
    act(() => useStore.getState().applyRunController('run_1', bob.id))
    const chat = within(box.closest<HTMLElement>('[role="tabpanel"]')!)
    expect((await chat.findByRole('alert')).textContent).toContain('Nothing was sent. Your draft was kept.')
    expect(box).toHaveProperty('value', 'keep this draft')
    const suggestion = screen.getByText(/^Sends a suggestion/)
    expect(suggestion.className, 'the box\'s description, never a line under it').toBe('sr-only')
    expect(box.getAttribute('aria-describedby')).toBe(suggestion.id)
    expect(api.runRoomPost).not.toHaveBeenCalled()
    await userEvent.click(box)
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(box).toHaveProperty('value', ''))
    expect(socket.frames().slice(1)).toHaveLength(1)
    expect(api.runRoomPost).toHaveBeenCalledTimes(1)
    expect(vi.mocked(api.runRoomPost).mock.lastCall![0]).not.toHaveProperty('control_generation')
  })

  it('sends on Enter and carries the lease the viewer holds', async () => {
    open({}, 'session')
    attached(true)
    const box = screen.getByRole('textbox', { name: 'Message the agent' })
    expect(screen.getByText('Sends to the agent’s terminal.')).toBeDefined()
    const tooMany = Array.from({ length: 9 }, (_, index) => new File(['png'], `extra-${index}.png`, { type: 'image/png' }))
    await userEvent.upload(screen.getByLabelText('Choose files to attach'), tooMany)
    expect(screen.getByRole('alert').textContent).toContain('Attach at most 8 files.')
    await userEvent.type(box, 'run the tests')
    const posts = vi.mocked(api.runRoomPost).mock.calls.length
    fireEvent.keyDown(box, { key: 'Enter' })
    await waitFor(() => expect(api.runRoomPost).toHaveBeenCalledWith(expect.objectContaining({
      kind: 'steer_request', body: 'run the tests', control_generation: 3,
    })))
    await waitFor(() => expect((box as HTMLTextAreaElement).value).toBe(''))
    expect(vi.mocked(api.runRoomPost).mock.calls.length).toBe(posts + 1)
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('lists Enter as Send in the shortcuts reference while the composer has focus', async () => {
    open({}, 'session')
    attached(true)
    render(<ShortcutsDialog />)
    act(() => screen.getByRole('textbox', { name: 'Message the agent' }).focus())
    act(() => useStore.getState().setShortcutsOpen(true))
    const reference = await screen.findByRole('dialog', { name: 'Keyboard shortcuts' })
    expect(within(reference).getByText('Send the message, or steer the running turn')).toBeDefined()
  })

  it('focuses the composer when the route asks for it', async () => {
    const View = lookupRoute('run')!
    useStore.getState().upsertRun(run())
    const params = { runId: 'run_1', view: 'session', focus: 'composer' }
    useStore.setState({ route: { name: 'run', params } })
    render(<View params={params} />)
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('textbox', { name: 'Message the agent' })))
  })

  it('unwinds Escape from an empty composer to the timeline, then to the board', async () => {
    open({}, 'session')
    const box = screen.getByRole('textbox', { name: 'Message the agent' })
    act(() => box.focus())
    await userEvent.keyboard('{Escape}')
    expect(document.activeElement).not.toBe(box)
    expect(useStore.getState().route.name).toBe('run')
    await userEvent.keyboard('{Escape}')
    expect(useStore.getState().route.name).toBe('board')
  })

  it('says a message waits for delivery when another member controls the run', () => {
    open({ controller_member_id: bob.id }, 'session')
    expect(screen.getByText('Sends a suggestion. Delivers in 45 s unless the controller decides sooner.')).toBeDefined()
  })

  it('shows a failed send at the composer and keeps the draft', async () => {
    vi.mocked(api.runRoomPost).mockRejectedValueOnce(new Error('403 forbidden: steering is not allowed'))
    open({}, 'session')
    const box = screen.getByRole('textbox', { name: 'Message the agent' })
    await userEvent.type(box, 'run the tests')
    fireEvent.keyDown(box, { key: 'Enter' })
    expect((await screen.findByRole('alert')).textContent).toContain('403 forbidden: steering is not allowed')
    expect((box as HTMLTextAreaElement).value).toBe('run the tests')
  })

  it('waits for a send that outlives it, and sends a failed one again under the same key', async () => {
    xterm.enabled = false
    const View = lookupRoute('run')!
    let settle = { resolve: (_: { message: ReturnType<typeof roomMessage> }) => {}, reject: (_: Error) => {} }
    const pending = () => new Promise<{ message: ReturnType<typeof roomMessage> }>((resolve, reject) => { settle = { resolve, reject } })
    vi.mocked(api.runRoomPost).mockReset().mockImplementationOnce(pending).mockImplementationOnce(pending)
    const view = open({}, 'session')
    await userEvent.type(screen.getByRole('textbox', { name: 'Message the agent' }), 'run the tests')
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    view.rerender(<p>Board</p>)
    view.rerender(<View params={{ runId: 'run_1', view: 'session' }} />)
    const waiting = screen.getByRole('textbox', { name: 'Message the agent' })
    expect(waiting).toMatchObject({ value: 'run the tests', readOnly: true })
    expect(screen.getByRole('button', { name: 'Sending…' })).toHaveProperty('disabled', true)
    fireEvent.keyDown(waiting, { key: 'Enter' })
    act(() => settle.reject(new Error('403 forbidden: steering is not allowed')))
    await waitFor(() => expect(waiting).toMatchObject({ value: 'run the tests', readOnly: false }))

    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    act(() => settle.resolve({ message: roomMessage() }))
    await waitFor(() => expect(waiting).toHaveProperty('value', ''))
    const [failed, resent] = vi.mocked(api.runRoomPost).mock.calls
    expect(vi.mocked(api.runRoomPost)).toHaveBeenCalledTimes(2)
    expect(resent![0].idempotency_key).toBe(failed![0].idempotency_key)
  })

  it('says it is still waiting past the deadline, and Cancel unlocks the draft for a resend under the same key', async () => {
    const hang = () => new Promise<never>(() => {})
    vi.mocked(api.runRoomPost).mockReset().mockImplementationOnce(hang).mockImplementationOnce(hang)
    open({}, 'session')
    const box = screen.getByRole('textbox', { name: 'Message the agent' })
    await userEvent.type(box, 'run the tests')
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.keyDown(box, { key: 'Enter' })
      expect(screen.getByRole('button', { name: 'Sending…' })).toHaveProperty('disabled', true)
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      expect(screen.getByRole('button', { name: 'Still waiting for the server…' })).toHaveProperty('disabled', true)
      fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
      expect(box).toMatchObject({ value: 'run the tests', readOnly: false })
      fireEvent.keyDown(box, { key: 'Enter' })
      const [first, second] = vi.mocked(api.runRoomPost).mock.calls
      expect(second![0].idempotency_key).toBe(first![0].idempotency_key)
    } finally {
      vi.useRealTimers()
    }
  })

  it.each([
    { status: 'completed' },
    { status: 'failed', mode: 'headless' },
    { status: 'provisioning' },
    { member_id: bob.id, protected: true },
  ] as const)('does not accept messages when the session is unavailable: %j', (over) => {
    useStore.setState({ info: { ...serverInfo, member: { ...alice, role: 'collaborator' } } })
    open(over, 'session')
    expect(screen.queryByRole('textbox', { name: 'Message the agent' })).toBeNull()
  })
})

describe('the desktop header row', () => {
  /**
   * Lays the header row out at `width()` as Chromium would: 500px for what never folds, 300px under 560px where the reason has
   * gone, 40px for each word of the state, 164px for the pull request with its gap, 64px for a Review button,
   * and 118px for the panel bar, which never folds.
   */
  function laidOut(width: () => number) {
    const header = () => document.querySelector<HTMLElement>('[data-slot=pane-header]')!
    const needs = () => (width() < 560 ? 300 : 500)
      + (wordsFolded() ? 0 : header().querySelectorAll('[data-fold=text]').length * 40)
      + (pullRequestInRow() ? 164 : 0)
      + (within(header()).queryByRole('button', { name: 'Review' }) ? 64 : 0)
      + 118
    const row = (node: Element) => node.matches('[data-slot=pane-header]')
    vi.spyOn(Element.prototype, 'clientWidth', 'get').mockImplementation(function (this: Element) { return row(this) ? width() : 0 })
    vi.spyOn(Element.prototype, 'scrollWidth', 'get').mockImplementation(function (this: Element) { return row(this) ? Math.max(width(), needs()) : 0 })
    vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockImplementation(function (this: HTMLElement) {
      return this.matches('[data-slot=state-reason]') ? Math.max(0, width() - needs()) : 0
    })
    const observers = new Set<{ callback: ResizeObserverCallback; targets: Element[] }>()
    vi.stubGlobal('ResizeObserver', class {
      readonly targets: Element[] = []
      constructor(readonly callback: ResizeObserverCallback) {
        observers.add(this)
      }
      observe(target: Element) {
        this.targets.push(target)
      }
      unobserve() {}
      disconnect() {
        observers.delete(this)
      }
    })
    // The row's observers hear its new size, as a tile resize tells them.
    return () => act(() => [...observers].filter(({ targets }) => targets.some(row)).forEach(({ callback, targets }) => {
      callback(targets.map((target) => ({ target, contentRect: row(target) ? { width: width(), height: 32 } : target.getBoundingClientRect() }) as unknown as ResizeObserverEntry), {} as ResizeObserver)
    }))
  }

  const wordsFolded = () => document.querySelector('[data-slot=pane-header]')!.className.includes('[data-fold=text]]:sr-only')
  const pullRequestInRow = () => screen.queryByRole('group', { name: 'Pull request' }) !== null
  const switchesInRow = () => screen.queryByRole('group', { name: 'Panels' }) !== null

  it('lets the words go first, then moves the pull request into More, keeps the panel bar, and brings each back as room returns', async () => {
    xterm.enabled = false
    wide()
    const origin = 'git@github.com:acme/app.git'
    useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
    const status = await api.runGitStatus({ run_id: 'run_1' })
    const none = await api.runPRFeedback({ run_id: 'run_1' } as Parameters<typeof api.runPRFeedback>[0])
    vi.spyOn(api, 'runGitStatus').mockResolvedValue({ ...status, remotes: [{ name: 'origin', fetch_urls: [origin], push_urls: [origin] }] })
    vi.spyOn(api, 'runPRFeedback').mockResolvedValue({
      ...none,
      pull_request: {
        number: 7, url: 'https://github.com/acme/app/pull/7', state: 'open', title: 'Retry uploads', draft: false,
        repository: 'acme/app', base_branch: 'main', head_repository: 'acme/app', head_branch: status.branch, head_oid: status.head,
      },
    })
    let width = 2000
    const resized = laidOut(() => width)
    follow({ mode: 'acp', acp: true })
    await waitFor(() => expect(pullRequestInRow()).toBe(true))
    const words = document.querySelectorAll('[data-slot=pane-header] [data-fold=text]').length * 40
    const full = 500 + words + 164 + 118
    expect([wordsFolded(), switchesInRow()]).toEqual([false, true])

    width = full - 1
    resized()
    expect([wordsFolded(), pullRequestInRow(), switchesInRow()]).toEqual([true, true, true])

    width = full - words - 1
    resized()
    expect([wordsFolded(), pullRequestInRow(), switchesInRow()]).toEqual([true, false, true])
    fireEvent.pointerDown(screen.getByRole('button', { name: 'More' }), { button: 0, ctrlKey: false })
    expect(screen.getByRole('menuitem', { name: /Pull request #7/ })).toBeDefined()
    fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })

    width = 500 + 118 + 166
    resized()
    expect(pullRequestInRow()).toBe(false)
    width += 1
    resized()
    expect([wordsFolded(), pullRequestInRow()]).toEqual([true, true])

    // Under 560px the pull request is in More by rule and the words come back; widening again, they give way to it first.
    width = 700
    resized()
    expect([wordsFolded(), pullRequestInRow()]).toEqual([true, false])
    width = 550
    resized()
    expect(wordsFolded()).toBe(false)
    width = 750
    resized()
    expect([wordsFolded(), pullRequestInRow(), switchesInRow()]).toEqual([true, false, true])

    width = full + 3
    resized()
    expect([wordsFolded(), pullRequestInRow(), switchesInRow()]).toEqual([false, true, true])
  })

  it("hands the keyboard to a panel's chip when its Close takes the panel away", () => {
    xterm.enabled = false
    wide()
    follow({ mode: 'acp', acp: true })
    fireEvent.click(panelSwitch('Changes'))
    const close = screen.getByRole('button', { name: 'Close Changes' })
    act(() => close.focus())
    fireEvent.click(close)
    expect(document.activeElement).toBe(panelSwitch('Changes'))
    expect(panelSwitch('Changes').getAttribute('aria-pressed')).toBe('false')
  })

})
