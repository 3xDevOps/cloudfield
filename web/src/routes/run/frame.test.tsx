import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { preloadChunks } from '@/components/lazy-chunk'
import type * as apiModule from '@/lib/api'
import { api } from '@/lib/api'
import type { Run } from '@/lib/types'
import { ShortcutsDialog } from '@/components/shortcuts'
import type * as xtermHostModule from '@/components/xterm-host'
import { openRunLink } from '@/routes/browser/open'
import { openInFiles } from '@/routes/files/open'
import { lookupRoute } from '@/routes/registry'
import { useRunRoom } from '@/routes/run/room'
import '@/routes/run'
import { useStore } from '@/store'
import { optimisticDeadlineMs } from '@/store/optimistic'
import { emptyTiles } from '@/store/tiles'
import { applyEvent } from '@/store/sync'
import { agentInfo, alice, bob, fakeApi, roomMessage, run, serverInfo, workspace } from '@/test/fixtures'
import { ApiError } from '@/lib/api'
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

beforeAll(() => preloadChunks())

beforeEach(() => {
  xterm.enabled = true
  StubSocket.install()
  useStore.setState({
    hydrated: true,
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
    const views = screen.getByRole('tablist', { name: 'Session views' })
    expect(within(views).getByRole('tab', { name: 'Terminal' }).getAttribute('aria-selected')).toBe('true')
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
      const strip = within(screen.getByRole('banner')).getByRole('tablist', { name: 'Session views' })
      // As icons the switch keeps its width: the payer's badge never pushes a view out of sight.
      expect(strip.className).toContain('shrink-0')
      return within(strip).getAllByRole('tab').map((tab) => tab.getAttribute('aria-label'))
    }
    const view = open({ account_member_id: bob.id, account_login: 'lgn-console0001', account_login_name: 'console', account_login_per_use: true })
    let badge = await within(screen.getByRole('banner')).findByTitle("Billed per use to Bob's account, login console")
    expect(within(badge).getByText("Per use · Bob's")).toBeDefined()
    expect(within(badge).getByText("Billed per use to Bob's account, login console").className).toContain('sr-only')
    expect(screen.queryByText("On Bob's account, login console")).toBeNull()
    expect(screen.getByRole('banner').textContent).not.toContain('Standard')
    const teammate = viewNames()
    view.unmount()

    open({ account_member_id: alice.id, account_login: 'lgn-console0001', account_login_name: 'console', account_login_per_use: true })
    badge = await within(screen.getByRole('banner')).findByTitle('Billed per use to your account, login console')
    expect(within(badge).getByText('Per use · yours')).toBeDefined()
    expect(viewNames()).toEqual(teammate)
    expect(teammate).toEqual(['Chat', 'Terminal', 'Changes', 'Files', 'Browser'])
  })

  it('folds the state to its dot when a narrow row is still full, and keeps it for a screen reader', async () => {
    const measure = HTMLElement.prototype.getBoundingClientRect
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      return this.dataset.slot === 'pane-header' ? DOMRect.fromRect({ width: 420, height: 32 }) : measure.call(this)
    })
    // The label is squeezed: it needs 54px and has fewer.
    vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(function (this: HTMLElement) {
      return this.parentElement?.title.startsWith('Working') && this.previousElementSibling ? 54 : 0
    })
    open({ account_member_id: bob.id, account_login: 'lgn-work0000001', account_login_name: 'work' })
    const banner = await screen.findByRole('banner')
    const label = within(banner).getByText('Working')
    await waitFor(() => expect(label.className).toBe('sr-only'))
    expect(label.getAttribute('role')).toBe('status')
    expect(label.previousElementSibling).not.toBeNull()
    expect(within(banner).getByText("Bob's login work")).toBeDefined()
    expect(within(within(banner).getByRole('tablist', { name: 'Session views' })).getAllByRole('tab')).toHaveLength(5)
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
    expect(label.className).toBe('font-medium')
    expect(label.parentElement!.className).toContain('shrink-0')
    expect(within(banner).getByRole('tablist', { name: 'Session views' }).className).not.toContain('shrink-0')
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
    open({ account_member_id: bob.id, account_login: 'lgn-work0000001', account_login_name: 'work' })
    const line = await within(screen.getByRole('banner')).findByText("Bob's login work")
    expect(line.title).toBe("On Bob's account, login work")
    expect(screen.getByRole('banner').textContent).not.toContain('Standard')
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
    await waitFor(() => expect(screen.getByTitle('Claude Code · Standard · opus · high')).toBeDefined())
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
    open({ mode: 'acp' })
    const views = screen.getByRole('tablist', { name: 'Session views' })
    expect(within(views).getByRole('tab', { name: 'Chat' }).getAttribute('aria-selected')).toBe('true')
    fireEvent.click(within(views).getByRole('tab', { name: 'Terminal' }))
    expect(await screen.findByText('No agent terminal')).toBeDefined()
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

  it('focuses the note field once, not on every later Details open', async () => {
    xterm.enabled = false
    open({ mode: 'acp' })
    fireEvent.pointerDown(screen.getByRole('button', { name: 'More' }), { button: 0, ctrlKey: false })
    await userEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: 'Leave a comment…' }))
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('textbox', { name: 'Add a note' })))
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('textbox', { name: 'Add a note' })).toBeNull())
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'More' }))
    await userEvent.click(screen.getByRole('button', { name: 'Show details' }))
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
    const { rerender } = open({}, 'changes')
    rerender(rerouted('session'))
    const changes = document.querySelector('[role=group][aria-label=Changes]')
    expect(changes?.closest('[inert]')).not.toBeNull()
  })

  it('cycles the views on ] and [', () => {
    open()
    fireEvent.keyDown(window, { key: ']' })
    expect(useStore.getState().route.params.view).toBe('changes')
    fireEvent.keyDown(window, { key: '[' })
    fireEvent.keyDown(window, { key: '[' })
    expect(useStore.getState().route.params.view).toBe('session')
  })
})

describe('the Trace view', () => {
  const views = () => within(screen.getByRole('tablist', { name: 'Session views' }))

  it('follows Session for an Enhanced run and mounts only while shown', () => {
    const view = open({ mode: 'acp', acp: true })
    expect(views().getAllByRole('tab').map((tab) => tab.textContent)).toEqual(['Chat', 'Trace', 'Terminal', 'Changes', 'Files', 'Browser'])
    expect(screen.queryByRole('tree', { name: 'Trace' })).toBeNull()
    view.rerender(rerouted('trace'))
    expect(screen.getByRole('tree', { name: 'Trace' })).toBeDefined()
    expect(screen.getByText('Tool calls')).toBeDefined()
    view.rerender(rerouted('session'))
    expect(screen.queryByRole('tree', { name: 'Trace' })).toBeNull()
  })

  it('is not offered for a Standard run, even by URL', () => {
    open({}, 'trace')
    expect(views().queryByRole('tab', { name: 'Trace' })).toBeNull()
    expect(views().getByRole('tab', { name: 'Terminal' }).getAttribute('aria-selected')).toBe('true')
  })
})

describe('the Files view', () => {
  const views = () => within(screen.getByRole('tablist', { name: 'Session views' }))

  it('sits between Changes and Browser, and stays for a finished run that still has its checkout', () => {
    const live = open()
    expect(views().getAllByRole('tab').map((tab) => tab.textContent)).toEqual(['Chat', 'Terminal', 'Changes', 'Files', 'Browser'])
    live.unmount()
    open({ status: 'completed' })
    expect(views().getAllByRole('tab').map((tab) => tab.textContent)).toEqual(['Chat', 'Terminal', 'Changes', 'Files'])
  })

  it('is not offered once the checkout is gone or by a gateway that cannot list files', () => {
    const merged = open({ status: 'merged' }, 'files')
    expect(views().queryByRole('tab', { name: 'Files' })).toBeNull()
    expect(views().getByRole('tab', { name: 'Terminal' }).getAttribute('aria-selected')).toBe('true')
    merged.unmount()
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['run.list'], ws: ['events', 'attach'] } })
    open()
    expect(views().queryByRole('tab', { name: 'Files' })).toBeNull()
  })

  it('opens a file a link names without leaving the run, and keeps its editor behind the other views', async () => {
    vi.mocked(api.filesRead).mockResolvedValue({ content: 'one\ntwo\n', truncated: false, binary: false, size: 8, revision: 'r1', writable: true })
    const view = open({}, 'session')
    const View = lookupRoute('run')!
    act(() => openInFiles('run_1', { path: 'notes.md', line: 2 }))
    view.rerender(<View params={useStore.getState().route.params} />)
    expect(views().getByRole('tab', { name: 'Files' }).getAttribute('aria-selected')).toBe('true')
    const editor = await screen.findByRole('textbox', { name: 'Edit notes.md' })
    await waitFor(() => expect(document.querySelector('.cm-marked-line')?.textContent).toBe('two'))

    view.rerender(rerouted('session'))
    expect(editor.isConnected).toBe(true)
    expect(editor.closest('[inert]')).not.toBeNull()
  })

  it('keeps the session’s presence in the header row, which takes no room of its own', () => {
    const view = open({ mode: 'acp' }, 'session')
    const row = screen.getByRole('toolbar', { name: 'Session actions' })
    expect(within(row).getByRole('group', { name: 'Multiplayer controls' })).toBeDefined()
    view.rerender(rerouted('files'))
    expect(within(row).getByRole('group', { name: 'Multiplayer controls' })).toBeDefined()
    expect(row.closest('header')!.className).toContain('h-8')
  })
})

describe('the Browser view', () => {
  const views = () => within(screen.getByRole('tablist', { name: 'Session views' }))

  it('is offered for every live run the gateway can serve it for, before any browser has started', () => {
    open()
    expect(views().getByRole('tab', { name: 'Browser' })).toBeDefined()
    expect(api.devBrowserOpen).not.toHaveBeenCalled()
  })

  it('is not offered for a finished run or by a gateway without the browser', () => {
    const finished = open({ status: 'completed' })
    expect(views().queryByRole('tab', { name: 'Browser' })).toBeNull()
    finished.unmount()
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['run.list'], ws: ['events', 'attach'] } })
    open()
    expect(views().queryByRole('tab', { name: 'Browser' })).toBeNull()
  })

  it('keeps the session’s presence in the header row beside the Browser’s own toolbar', async () => {
    const view = open({ mode: 'acp' }, 'session')
    const row = within(screen.getByRole('toolbar', { name: 'Session actions' }))
    expect(await row.findByRole('group', { name: 'Multiplayer controls' })).toBeDefined()
    view.rerender(rerouted('browser'))
    expect(row.getByRole('group', { name: 'Multiplayer controls' })).toBeDefined()
    expect(screen.getByRole('toolbar', { name: 'Browser' })).toBeDefined()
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

describe('switching the mode from More', () => {
  async function openMore() {
    const trigger = screen.getByRole('button', { name: 'More' })
    trigger.focus()
    await userEvent.keyboard('{Enter}')
    return within(await screen.findByRole('menu'))
  }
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
    expect((await openMore()).getByRole('menuitem', { name: /Enhanced adapter not installed · Set up/ })).toBeDefined()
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
    open({ mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', reason: 'turn interrupted' }, 'changes')
    fireEvent.click(within(screen.getByRole('toolbar', { name: 'Session actions' })).getByRole('button', { name: 'Reply' }))
    expect(useStore.getState().route.params.view).toBe('session')
    expect(useStore.getState().runViewMemory.run_1).toBe('changes')
  })

  it('allows a sudo command from the Details card it reveals', async () => {
    vi.mocked(api.runInputRespond).mockResolvedValue({ status: 'answered' })
    const title = 'Session as root in /workspace: apt-get install -y jq'
    open({ status: 'needs-attention', pending_inputs: [{ id: 'sudo-1', session_id: 'aether-sudo', kind: 'permission', title }] }, 'session')
    expect(screen.getByText('Permission requested')).toBeDefined()
    fireEvent.click(within(screen.getByRole('toolbar', { name: 'Session actions' })).getByRole('button', { name: 'Answer' }))
    const details = await screen.findByRole('dialog', { name: 'Session details' })
    const card = within(details).getByText(title).closest('[data-slot=request-card]') as HTMLElement
    fireEvent.click(within(card).getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(api.runInputRespond).toHaveBeenCalledWith('run_1', 'sudo-1', 'allow-once'))
  })

  it('reviews an unseen failure on Changes', () => {
    open({ status: 'needs-attention', state: 'failed', outcome_unseen: true })
    fireEvent.click(screen.getByRole('button', { name: 'Review' }))
    expect(useStore.getState().route.params.view).toBe('changes')
  })

  it('answers a teammate question from the Details card it reveals', async () => {
    const question = roomMessage({ id: 'q_1', kind: 'question', actor_id: bob.id, body: 'keep the prefix?' })
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [question] })
    open({ unanswered_questions: 1 })
    fireEvent.click(await screen.findByRole('button', { name: 'Answer' }))
    const details = await screen.findByRole('dialog', { name: 'Session details' })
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
    fireEvent.click(screen.getByRole('button', { name: 'Show details' }))
    return within(await screen.findByRole('dialog', { name: 'Session details' }))
  }

  it('resizes the desktop details panel from its left edge and saves the bounded width', async () => {
    atViewport(1600)
    open()
    const panel = await details()
    const handle = panel.getByRole('separator', { name: 'Resize session details' })
    expect(handle.getAttribute('aria-valuenow')).toBe('320')
    handle.focus()
    fireEvent.keyDown(handle, { key: 'ArrowLeft' })
    expect(useStore.getState().runDetailsWidth).toBe(336)
    fireEvent.pointerDown(handle, { clientX: 400 })
    fireEvent.pointerMove(window, { clientX: 390 })
    fireEvent.pointerUp(window)
    expect(useStore.getState().runDetailsWidth).toBe(346)
    fireEvent.keyDown(handle, { key: 'Home' })
    expect(useStore.getState().runDetailsWidth).toBe(320)
    fireEvent.keyDown(handle, { key: 'End' })
    expect(useStore.getState().runDetailsWidth).toBe(560)
    expect(JSON.parse(localStorage.getItem('aether.ui')!).state.runDetailsWidth).toBe(560)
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

  it('shows a failed first read of agent messages with the server message and reads again on Retry', async () => {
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

  it('lists what waits on the viewer, the notes and the run record', async () => {
    open({ pending_inputs: [{ id: 'in_1', session_id: 's', kind: 'question' }] })
    const panel = await details()
    expect(panel.getByRole('region', { name: 'Needs you' })).toBeDefined()
    expect(panel.getByText('The agent asks a question')).toBeDefined()
    expect(panel.getByText('Answer in the terminal.')).toBeDefined()
    const facts = panel.getByRole('region', { name: 'Details' })
    expect(within(facts).getByText('Owner')).toBeDefined()
    expect(within(facts).getByText('aether/run-1-checkout')).toBeDefined()
  })

  it('shows a stalled session in Needs you with its age and a Reply', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [] })
    const since = new Date(Date.now() - 12 * 60_000).toISOString()
    open({
      mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', cause: 'wait-fault', stalled: 'owed-wake', status_changed_at: since,
      reason: 'wait broken: mail from run-abc123 has been unread since 2026-11-29 03:12 UTC and started no turn',
    }, 'changes')
    const needs = within((await details()).getByRole('region', { name: 'Needs you' }))
    const card = needs.getByText('Stalled: mail from run-abc123 has been unread since 2026-11-29 03:12 UTC and started no turn · reply to continue')
      .closest('[data-slot=request-card]') as HTMLElement
    expect(within(card).getByText('12m').getAttribute('datetime')).toBe(since)
    expect(within(card).getByRole('button', { name: 'Reply' })).toBeDefined()
  })

  it('dates a permission in Details and the header from when it opened, not from the turn', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [] })
    const opened = new Date(Date.now() - 12 * 60_000).toISOString()
    const turn = new Date(Date.now() - 45 * 60_000).toISOString()
    open({
      status: 'running', state: 'needs-you', cause: 'human', status_changed_at: turn, needs_you_since: opened,
      pending_inputs: [{ id: 'permission_1', session_id: 'session_1', kind: 'permission' }],
    }, 'changes')
    const needs = within((await details()).getByRole('region', { name: 'Needs you' }))
    const card = needs.getByText('The agent asks for permission').closest('[data-slot=request-card]') as HTMLElement
    expect(within(card).getByText('12m').getAttribute('datetime')).toBe(opened)
    expect(document.querySelector('[title^="Needs you since 12 minutes ago"]')).not.toBeNull()
  })

  it('keeps a dated request\'s age in Details when another request opens beside it', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [] })
    const opened = new Date(Date.now() - 12 * 60_000).toISOString()
    const first = { id: 'permission_1', session_id: 'session_1', kind: 'permission' as const }
    const second = { id: 'question_1', session_id: 'session_1', kind: 'question' as const }
    open({ status: 'running', state: 'needs-you', cause: 'human', status_changed_at: new Date(Date.now() - 45 * 60_000).toISOString(), needs_you_since: opened, pending_inputs: [first] }, 'changes')
    // The new request leaves the snapshot's time behind; the attention item dates the one it shows.
    act(() => {
      useStore.getState().applyRunInput('run_1', [first, second])
      useStore.getState().setAttention([{ kind: 'permission', run_id: 'run_1', workspace_id: workspace.id, title: 't', harness: 'claude', reason: 'Permission: answer in the terminal', since: opened, request: { id: first.id, kind: first.kind } }])
    })
    const needs = within((await details()).getByRole('region', { name: 'Needs you' }))
    const card = (title: string) => needs.getByText(title).closest('[data-slot=request-card]') as HTMLElement
    expect(within(card('The agent asks for permission')).getByText('12m').getAttribute('datetime')).toBe(opened)
    expect(within(card('The agent asks a question')).queryByText('12m')).toBeNull()
  })

  it('keeps the header\'s age of a teammate question on a server without needs_you_since', async () => {
    const question = roomMessage({ id: 'q_1', kind: 'question', actor_id: bob.id, body: 'keep the prefix?', created_at: new Date(Date.now() - 15 * 60_000).toISOString() })
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [question] })
    open({ status: 'running', state: 'working', unanswered_questions: 1, status_changed_at: new Date(Date.now() - 60 * 60_000).toISOString() }, 'changes')
    act(() => useStore.setState({ requestTimesSent: false }))
    await waitFor(() => expect(document.querySelector('[title^="Needs you since 1 hour ago"]')).not.toBeNull())
  })

  it('gives a request no age in Details on a server that may predate request times, whatever its attention item says', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [] })
    const permission = { id: 'permission_1', session_id: 'session_1', kind: 'permission' as const }
    open({ status: 'running', state: 'needs-you', cause: 'human', status_changed_at: new Date(Date.now() - 60 * 60_000).toISOString(), pending_inputs: [permission] }, 'changes')
    act(() => {
      useStore.setState({ requestTimesSent: false })
      useStore.getState().setAttention([{ kind: 'permission', run_id: 'run_1', workspace_id: workspace.id, title: 't', harness: 'claude', reason: 'Permission: answer in the terminal', since: new Date(Date.now() - 60 * 60_000).toISOString(), request: { id: permission.id, kind: permission.kind } }])
    })
    const needs = within((await details()).getByRole('region', { name: 'Needs you' }))
    const card = needs.getByText('The agent asks for permission').closest('[data-slot=request-card]') as HTMLElement
    expect(within(card).queryByText('1h')).toBeNull()
  })

  it('shows the age it knows on the Details card of an Enhanced request Chat has not delivered', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [] })
    const permission = { id: 'permission_1', session_id: 'session_1', kind: 'permission' as const }
    const opened = new Date(Date.now() - 12 * 60_000).toISOString()
    open({ mode: 'acp', acp: true, status: 'running', state: 'needs-you', cause: 'human', status_changed_at: new Date(Date.now() - 45 * 60_000).toISOString(), pending_inputs: [permission] }, 'changes')
    act(() => {
      useStore.setState({ requestTimesSent: true })
      useStore.getState().setAttention([{ kind: 'permission', run_id: 'run_1', workspace_id: workspace.id, title: 't', harness: 'claude', reason: 'Permission requested', since: opened, request: { id: permission.id, kind: permission.kind } }])
    })
    const needs = within((await details()).getByRole('region', { name: 'Needs you' }))
    const card = needs.getByText('Permission requested').closest('[data-slot=request-card]') as HTMLElement
    expect(within(card).getByText('12m').getAttribute('datetime')).toBe(opened)
  })

  it('gives a broken wait from a server without stalled or needs_you_since no age in Details', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [] })
    open({
      mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', cause: 'wait-fault', status_changed_at: new Date(Date.now() - 12 * 60_000).toISOString(),
      reason: 'wait broken: pr:o/r#12:checks resolved, but the agent was not woken',
    }, 'changes')
    act(() => useStore.setState({ requestTimesSent: false }))
    const needs = within((await details()).getByRole('region', { name: 'Needs you' }))
    const card = needs.getByText('Wait broken: pr:o/r#12:checks resolved, but the agent was not woken · reply to continue').closest('[data-slot=request-card]') as HTMLElement
    expect(within(card).queryByText('12m')).toBeNull()
    expect(within(card).getByRole('button', { name: 'Reply' })).toBeDefined()
  })

  it('shows the size of the run\'s own container and no other', async () => {
    useStore.setState({
      info: {
        ...serverInfo,
        disk: {
          ...serverInfo.disk!,
          containers: [
            { owner_kind: 'run', owner_id: 'run_2', bytes: 9 * 1024 * 1024 * 1024 },
            { owner_kind: 'run', owner_id: 'run_1', bytes: 3 * 1024 * 1024 * 1024 },
          ],
        },
      },
    })
    open()
    const facts = within((await details()).getByRole('region', { name: 'Details' }))
    expect(facts.getByText('Sandbox size').nextElementSibling?.textContent).toBe('3.0 GB outside the mounted home, checkout and cache')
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

  it('shows a Failed run that needs review as its card', async () => {
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [] })
    open({ status: 'needs-attention', state: 'failed', reason: 'enhanced turn failed: EOF', outcome_unseen: true }, 'terminal')
    const section = within((await details()).getByRole('region', { name: 'Needs you' }))
    expect(section.queryByText('Nothing is waiting on you.')).toBeNull()
    expect(section.getByText('Turn failed: EOF')).toBeDefined()
    expect(section.getByRole('button', { name: 'Review' })).toBeDefined()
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

  it('lets the member in control type a held mail wake now or dismiss it, and keeps a refused one with its reason', async () => {
    const wake = roomMessage({
      id: 'wake_1', kind: 'steer_request', state: 'queued', via: 'agent mail', deliver_after: '2099-01-01T00:00:00Z',
      body: '2 unread messages from other agents. Cloudfield will type a line telling the agent to read its inbox. It waits while someone is typing in the terminal.',
    })
    vi.mocked(api.runRoomList).mockResolvedValue({ messages: [wake] })
    open({ controller_member_id: alice.id, harness: 'gemini' })
    fireEvent.click(await within(screen.getByRole('toolbar', { name: 'Session actions' })).findByRole('button', { name: 'Agent mail' }))
    const panel = within(await screen.findByRole('dialog', { name: 'Session details' }))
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
    expect(within(panel.getByRole('region', { name: 'Notes' })).getAllByText('reviewing now')).toHaveLength(1)
  })

  it('keeps a note refused while Details was closed, with its text and error', async () => {
    const post = heldPost()
    open()
    let panel = await details()
    await userEvent.type(panel.getByRole('textbox', { name: 'Add a note' }), 'reviewing now{Enter}')
    fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Session details' })).toBeNull())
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
      expect(notes.getAllByText('reviewing now')).toHaveLength(1)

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

  it('says a message waits for delivery when the viewer does not control the run', () => {
    open({}, 'session')
    expect(screen.getByText('Delivers in 45 s unless the controller decides sooner.')).toBeDefined()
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
