import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Component, useState } from 'react'
import type { ComponentType } from 'react'
import { api } from '@/lib/api'
import { useKeybindings } from '@/lib/keybindings'
import { SidePanel, SidePanelSlot } from '@/components/shell/side-panel'
import type { RouteProps } from '@/routes/registry'
import { toRecord } from '@/store/runs'
import { useStore } from '@/store'
import { usePageRoute } from '@/store/hooks'
import { agentInfo, alice, run, serverInfo, workspace } from '@/test/fixtures'
import { atWindowWidth } from '@/test/viewport'

const routeRegistry = vi.hoisted(() => ({
  current: {} as Record<string, ComponentType<RouteProps>>,
}))

vi.mock('@/routes', () => ({
  lookupRoute: (name: string) => routeRegistry.current[name],
}))

vi.mock('@/lib/api', async (importOriginal) => ({ ...await importOriginal<typeof import('@/lib/api')>(), api: (await import('@/test/fixtures')).fakeApi() }))

import { CenterView, focusView } from '@/components/shell/center-view'

const mounts: Record<string, number> = {}
const unmounts: Record<string, number> = {}
const sockets: Record<string, Array<{ close: () => void }>> = {}
let boardMounts = 0
let boardUnmounts = 0
const runIDs = ['run_a', 'run_b']

class StubTerminal extends Component<RouteProps> {
  private readonly socket = { close: vi.fn() }

  componentDidMount() {
    const runID = this.props.params.runId ?? ''
    mounts[runID] = (mounts[runID] ?? 0) + 1
    ;(sockets[runID] ??= []).push(this.socket)
  }

  componentWillUnmount() {
    const runID = this.props.params.runId ?? ''
    unmounts[runID] = (unmounts[runID] ?? 0) + 1
    this.socket.close()
  }

  render() {
    const runID = this.props.params.runId ?? ''
    return <div data-testid={`terminal-${runID}`}>terminal {runID}</div>
  }
}

class StubBoard extends Component<RouteProps> {
  componentDidMount() {
    boardMounts += 1
  }

  componentWillUnmount() {
    boardUnmounts += 1
  }

  render() {
    return <div data-testid="board">board</div>
  }
}

function setRoute(name: string, runID?: string) {
  act(() => {
    useStore.setState({
      route: { name, params: runID ? { runId: runID } : {} },
    })
  })
}

function seed() {
  for (const id of Object.keys(mounts)) delete mounts[id]
  for (const id of Object.keys(unmounts)) delete unmounts[id]
  for (const id of Object.keys(sockets)) delete sockets[id]
  boardMounts = 0
  boardUnmounts = 0
  routeRegistry.current = { run: StubTerminal, board: StubBoard }
  useStore.setState({
    identityKey: 'identity-a',
    terminalCacheEpoch: 0,
    runs: Object.fromEntries(
      runIDs.map((id) => [id, toRecord(run({ id }))]),
    ),
    route: { name: 'board', params: {} },
  })
}

beforeEach(seed)

describe('CenterView route mounting', () => {
  it('renders only the active registered route', () => {
    render(<CenterView />)
    expect(screen.getByTestId('board')).toBeDefined()
    expect(screen.queryByTestId('terminal-run_a')).toBeNull()

    setRoute('run', 'run_a')

    expect(screen.queryByTestId('board')).toBeNull()
    expect(screen.getByTestId('terminal-run_a')).toBeDefined()
  })

  it('unmounts the terminal when switching away', () => {
    render(<CenterView />)
    setRoute('run', 'run_a')
    expect(mounts.run_a).toBe(1)

    setRoute('board')

    expect(screen.queryByTestId('terminal-run_a')).toBeNull()
    expect(unmounts.run_a).toBe(1)
  })

  it('mounts a fresh terminal when revisiting a run', () => {
    render(<CenterView />)
    setRoute('run', 'run_a')
    setRoute('board')

    setRoute('run', 'run_a')

    expect(mounts.run_a).toBe(2)
    expect(unmounts.run_a).toBe(1)
    expect(screen.getByTestId('terminal-run_a')).toBeDefined()
  })

  it('preserves the terminal instance for the same run, identity, and epoch', () => {
    const view = render(<CenterView />)
    setRoute('run', 'run_a')
    const originalSocket = sockets.run_a[0]

    view.rerender(<CenterView />)
    act(() => {
      useStore.setState({ hydrated: true })
    })
    setRoute('run', 'run_a')

    expect(mounts.run_a).toBe(1)
    expect(unmounts.run_a).toBeUndefined()
    expect(originalSocket.close).not.toHaveBeenCalled()
    expect(screen.getByTestId('terminal-run_a')).toBeDefined()
  })

  it('keeps the run mounted when only its view changes', () => {
    render(<CenterView />)
    setRoute('run', 'run_a')

    act(() => {
      useStore.setState({ route: { name: 'run', params: { runId: 'run_a', view: 'changes' } } })
    })

    expect(mounts.run_a).toBe(1)
    expect(unmounts.run_a).toBeUndefined()
  })

  it('keeps the session view mounted when the run ID changes', () => {
    render(<CenterView />)
    setRoute('run', 'run_a')

    setRoute('run', 'run_b')

    expect(mounts.run_a).toBe(1)
    expect(unmounts.run_a).toBeUndefined()
    expect(screen.getByTestId('terminal-run_b')).toBeDefined()
  })

  it('disposes and remounts the terminal when the store identity changes', () => {
    render(<CenterView />)
    setRoute('run', 'run_a')
    const oldSocket = sockets.run_a[0]

    act(() => {
      useStore.setState({ identityKey: 'identity-b' })
    })

    expect(unmounts.run_a).toBe(1)
    expect(oldSocket.close).toHaveBeenCalledOnce()
    expect(mounts.run_a).toBe(2)
    expect(sockets.run_a[1].close).not.toHaveBeenCalled()
    expect(screen.getByTestId('terminal-run_a')).toBeDefined()
  })

  it('disposes and remounts the terminal when the event epoch changes', () => {
    render(<CenterView />)
    setRoute('run', 'run_a')
    const oldSocket = sockets.run_a[0]

    act(() => {
      useStore.setState({ terminalCacheEpoch: 1 })
    })

    expect(unmounts.run_a).toBe(1)
    expect(oldSocket.close).toHaveBeenCalledOnce()
    expect(mounts.run_a).toBe(2)
    expect(sockets.run_a[1].close).not.toHaveBeenCalled()
    expect(screen.getByTestId('terminal-run_a')).toBeDefined()
  })

  it('keeps a non-terminal route mounted across identity and epoch changes', () => {
    render(<CenterView />)

    act(() => {
      useStore.setState({ identityKey: 'identity-b', terminalCacheEpoch: 1 })
    })

    expect(boardMounts).toBe(1)
    expect(boardUnmounts).toBe(0)
    expect(screen.getByTestId('board')).toBeDefined()
  })

  it('redirects an unknown page to the board without a history entry', () => {
    window.history.replaceState(null, '', '/?page=nosuchpage')
    const entries = window.history.length
    render(<CenterView />)

    setRoute('nosuchpage')

    expect(useStore.getState().route).toEqual({ name: 'board', params: {} })
    expect(window.location.search).toBe('')
    expect(window.history.length).toBe(entries)
    expect(screen.getByTestId('board')).toBeDefined()
  })

  it('redirects a page the gateway does not offer once capabilities are known', () => {
    routeRegistry.current.timeline = StubBoard
    useStore.setState({
      hydrated: false,
      capabilities: { gateway: 'remote', methods: ['run.list'], ws: ['events'] },
    })
    render(<CenterView />)
    setRoute('timeline')
    expect(useStore.getState().route.name).toBe('timeline')

    act(() => {
      useStore.setState({ hydrated: true })
    })

    expect(useStore.getState().route).toEqual({ name: 'board', params: {} })
  })

  it('does not retain a hidden terminal across store and run changes', () => {
    render(<CenterView />)
    setRoute('run', 'run_a')
    setRoute('board')

    act(() => {
      useStore.setState({ identityKey: 'identity-b', runs: {} })
    })

    expect(screen.getByTestId('board')).toBeDefined()
    expect(screen.queryByTestId('terminal-run_a')).toBeNull()
    expect(unmounts.run_a).toBe(1)

    setRoute('run', 'run_a')
    expect(mounts.run_a).toBe(2)
  })
})

/** A page with something typed, a single-key shortcut and a route reader, as Home, Needs you or a session has. */
function TypedPage() {
  const [picked, setPicked] = useState(0)
  useKeybindings('request', { 'request-option-1': () => setPicked((n) => n + 1) })
  const tab = usePageRoute((route) => route.params.tab ?? 'none')
  return (
    <section>
      <h1 tabIndex={-1}>Home</h1>
      <input aria-label="Note" />
      <button type="button" onClick={() => useStore.getState().openLaunch()}>Start session</button>
      <p>Tab {tab}</p>
      <p>Picked {picked}</p>
    </section>
  )
}

describe('New session over the page it was opened from', () => {
  beforeEach(() => {
    routeRegistry.current.board = TypedPage
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ display_name: 'Claude Code', login_found: true })])
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice], shared_with: [] })
    vi.mocked(api.accountUsage).mockResolvedValue({ account_member_id: alice.id, providers: [] })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {} })
    localStorage.clear()
    useStore.setState({ hydrated: false, info: serverInfo, workspaces: { [workspace.id]: workspace }, activeWorkspace: workspace.id, launchDraft: null, closedLaunchDrafts: [] })
  })

  async function openFromPage() {
    await userEvent.click(screen.getByRole('button', { name: 'Start session' }))
    expect(useStore.getState().route.name).toBe('launch')
    await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Task')))
  }

  it('keeps what the page holds, hidden and inert under it, until Esc', async () => {
    render(<CenterView />)
    await userEvent.type(screen.getByRole('textbox', { name: 'Note' }), 'half a note')

    await openFromPage()
    const note = screen.getByDisplayValue('half a note')
    expect(note.closest('[inert]')?.className).toContain('invisible')
    // The page's terminal history and desktop preview set `visibility: visible` on their own parts, so New session paints over it.
    const launch = screen.getByRole('region', { name: 'New session' })
    expect([...launch.classList]).toEqual(expect.arrayContaining(['relative', 'z-10']))
    expect(launch.querySelector('[data-slot=launch-backdrop]')?.classList).toContain('bg-canvas')

    await userEvent.keyboard('{Escape}')

    expect(useStore.getState().route.name).toBe('board')
    expect(screen.getByRole('textbox', { name: 'Note' })).toBe(note)
    expect(note.closest('[inert]')).toBeNull()
  })

  it('hides the page\'s side panel, docked outside the main panel, until Esc', async () => {
    atWindowWidth(1920)
    useStore.setState({ sidePanelOpen: true })
    routeRegistry.current.board = () => <><TypedPage /><SidePanel label="Brief" tab="Brief"><p>Brief text</p></SidePanel></>
    render(<><main id="main"><CenterView /></main><SidePanelSlot /></>)
    const panel = await screen.findByRole('complementary', { name: 'Brief' })

    await openFromPage()
    expect(panel.hasAttribute('inert')).toBe(true)
    expect(panel.style.width).toBe('0px')

    await userEvent.keyboard('{Escape}')
    expect(panel.hasAttribute('inert')).toBe(false)
  })

  it('gives focus back to the control that opened it', async () => {
    render(<main id="main"><CenterView /></main>)
    const opener = screen.getByRole('button', { name: 'Start session' })

    await openFromPage()
    await userEvent.keyboard('{Escape}')

    await waitFor(() => expect(document.activeElement).toBe(opener))
  })

  it('keeps the page from answering its single-key shortcuts while it is covered', async () => {
    render(<CenterView />)
    await openFromPage()
    screen.getByRole('button', { name: 'Close' }).focus()

    await userEvent.keyboard('1')
    expect(screen.getByText('Picked 0')).toBeDefined()

    await userEvent.keyboard('{Escape}')
    screen.getByRole('button', { name: 'Start session' }).focus()
    await userEvent.keyboard('1')
    expect(screen.getByText('Picked 1')).toBeDefined()
  })

  it('gives the covered page the route it was left at', async () => {
    useStore.setState({ route: { name: 'board', params: { tab: 'history' } } })
    render(<CenterView />)

    await openFromPage()

    expect(screen.getByText('Tab history')).toBeDefined()
  })

  it('puts focus on its own heading, not the covered page\'s', async () => {
    render(<main id="main"><CenterView /></main>)
    await openFromPage()

    act(() => focusView())

    expect(document.activeElement).toBe(screen.getByRole('heading', { level: 1, name: 'New session' }))
  })

  it('lets the page go for the page a link or a launch moves to', async () => {
    render(<CenterView />)
    await openFromPage()

    setRoute('run', 'run_a')

    expect(screen.queryByRole('textbox', { name: 'Note' })).toBeNull()
    expect(screen.getByTestId('terminal-run_a').closest('[inert]')).toBeNull()
  })

  it('opens alone at its own address, with no page under it, and Esc goes Home', async () => {
    useStore.setState({ route: { name: 'launch', params: {} } })
    render(<CenterView />)
    await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Task')))
    expect(screen.queryByRole('button', { name: 'Start session' })).toBeNull()

    await userEvent.keyboard('{Escape}')

    expect(useStore.getState().route.name).toBe('board')
    expect(screen.getByRole('button', { name: 'Start session' })).toBeDefined()
  })
})
