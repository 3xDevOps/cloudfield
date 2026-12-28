import { Profiler } from 'react'
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import type { CloudfieldDesktop } from '@/components/shell/window-bar'
import type * as apiModule from '@/lib/api'
import { App } from '@/App'
import { preloadChunks } from '@/components/lazy-chunk'
import type * as lazyChunkModule from '@/components/lazy-chunk'
import { forgetHandedLink } from '@/lib/url-state'
import { useStore } from '@/store'
import { StubSocket } from '@/test/stub-socket'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})
vi.mock('@/components/lazy-chunk', async (importOriginal) => {
  const actual = await importOriginal<typeof lazyChunkModule>()
  return { ...actual, preloadChunks: vi.fn(actual.preloadChunks) }
})
// The shell opens the event stream on mount; keep it off the network.
beforeAll(() => {
  StubSocket.install()
})

afterAll(() => vi.unstubAllGlobals())

/**
 * Renders the app and acknowledges its subscription, which is what releases
 * the hydration fetch.
 */
async function mount(ui = <App />) {
  render(ui)
  await vi.waitFor(() => expect(StubSocket.opened.length).toBeGreaterThan(0))
  const socket = StubSocket.last()
  act(() => {
    socket.onopen?.()
    socket.onmessage?.({ data: JSON.stringify({ ok: true }) })
  })
}

/** The sidebar's run list; the board repeats every run task it shows. */
function sidebar() {
  return within(within(screen.getByRole('navigation', { name: 'Cloudfield' })).getByRole('region', { name: 'Sessions' }))
}

describe('App', () => {
  it('renders the shell and fills it from the server for a member who completed onboarding', async () => {
    useStore.getState().setOnboarded(true)
    await mount()
    expect(preloadChunks).not.toHaveBeenCalled()

    // Sidebar, from workspace.list + run.list: the scope on top, its runs
    // below.
    await vi.waitFor(() =>
      expect(sidebar().getByText('rewrite the checkout flow')).toBeDefined(),
    )
    expect(screen.getByRole('button', { name: 'Workspace: main-repo' })).toBeDefined()
    // Completed members keep the default board route. By role: the sidebar
    // nav entry carries the same words.
    expect(screen.getByRole('heading', { level: 1, name: 'Home' })).toBeDefined()
    // The footer, from server.info.
    expect(screen.getByRole('button', { name: /^Alice, / })).toBeDefined()
    expect(preloadChunks).toHaveBeenCalledTimes(1)
  })

  it('opens a sidebar row on the run\'s Terminal view', async () => {
    await mount()
    await vi.waitFor(() =>
      expect(sidebar().getByText('rewrite the checkout flow')).toBeDefined(),
    )

    const row = sidebar().getByRole('button', { name: /rewrite the checkout flow/ })
    fireEvent.click(row)

    expect(row.getAttribute('aria-current')).toBe('page')
    expect((await screen.findByRole('tab', { name: 'Terminal', selected: true })).closest('[aria-label="Main view"]')).not.toBeNull()
  })

  // The launch form is hosted by the shell, not by the palette: a button on
  // any surface opens the real dialog. Asserting the store alone would pass
  // even if nothing were mounted to answer it.
  it('opens the New session page from the sidebar, with no palette involved', async () => {
    await mount()
    const nav = await screen.findByRole('navigation', { name: 'Cloudfield' })
    const launch = await within(nav).findByRole('button', { name: 'New session' })

    fireEvent.click(launch)

    expect(await screen.findByRole('region', { name: 'New session' })).toBeDefined()
    expect(launch.getAttribute('aria-current')).toBe('page')
    expect(await screen.findByRole('combobox', { name: 'Workspace' })).toBeDefined()
    expect(useStore.getState().paletteOpen).toBe(false)
  })

  it('reveals a failed desktop launch and lets retry restore the shell without replaying', async () => {
    const shellWindow = window as Window & { cloudfieldDesktop?: CloudfieldDesktop }
    const previous = useStore.getState()
    window.sessionStorage.clear()
    shellWindow.cloudfieldDesktop = { platform: 'linux' }
    useStore.setState({
      hydrated: false,
      hydrationError: null,
      gatewayRestarting: false,
      streamDead: false,
      unreachable: null,
      paletteDialog: null,
    })
    vi.useFakeTimers()
    const app = render(<App />)

    try {
      act(() => useStore.setState({
        hydrationError: 'dial tcp: connection refused',
        unreachable: 'server',
      }))
      expect(app.container.querySelector('.launch-splash')).not.toBeNull()
      await act(async () => vi.advanceTimersByTime(600))
      await act(async () => vi.advanceTimersByTime(260))

      expect(app.container.querySelector('.launch-splash')).toBeNull()
      expect(screen.getByRole('alert').textContent).toContain('dial tcp: connection refused')
      await act(async () => fireEvent.click(screen.getByRole('button', { name: 'Retry connection' })))
      await act(async () => {
        const socket = StubSocket.last()
        socket.onopen?.()
        socket.onmessage?.({ data: JSON.stringify({ ok: true }) })
      })
      expect(screen.getByRole('navigation', { name: 'Cloudfield' })).toBeDefined()
      expect(app.container.querySelector('.launch-splash')).toBeNull()
    } finally {
      app.unmount()
      vi.useRealTimers()
      delete shellWindow.cloudfieldDesktop
      window.sessionStorage.clear()
      useStore.setState(previous, true)
    }
  })

  it('keeps a handed link\'s sign-in screen on screen while the saved server cannot answer', async () => {
    const previous = useStore.getState()
    const join = 'cloudfield://join?edge=https%3A%2F%2Fedge.example.test&server=abcdefghijklmnopqrstuvwxyz&invitation=inv-1#abcdefghijk23456'
    window.history.replaceState(null, '', `/?page=onboarding#join=${encodeURIComponent(join)}`)
    useStore.setState({ route: { name: 'onboarding', params: {} }, hydrated: false, gatewayRestarting: false, paletteDialog: null })
    const app = render(<App />)

    try {
      act(() => useStore.setState({ hydrationError: 'dial tcp: connection refused', unreachable: 'server' }))
      // This gateway serves no edge.join, so the screen hands the link to the desktop app or the CLI.
      expect(await screen.findByRole('region', { name: 'Link from a terminal' })).toBeDefined()
      expect(screen.queryByRole('button', { name: 'Retry connection' })).toBeNull()

      act(() => forgetHandedLink())
      expect(screen.getByRole('button', { name: 'Retry connection' })).toBeDefined()
    } finally {
      app.unmount()
      forgetHandedLink()
      useStore.setState(previous, true)
    }
  })

  it('keeps Link another server on screen while the saved server cannot answer, and the error page where the gateway cannot answer either', async () => {
    const previous = useStore.getState()
    useStore.setState({ route: { name: 'onboarding', params: { link: 'another' } }, hydrated: false, gatewayRestarting: false, paletteDialog: null })
    const app = render(<App />)

    try {
      act(() => useStore.setState({ hydrationError: 'dial tcp: connection refused', unreachable: 'server' }))
      expect(await screen.findByRole('heading', { level: 1, name: 'Sign in to Cloudfield' })).toBeDefined()
      expect(screen.queryByRole('button', { name: 'Retry connection' })).toBeNull()

      act(() => useStore.setState({ unreachable: 'gateway' }))
      expect(screen.getByRole('button', { name: 'Retry connection' })).toBeDefined()

      act(() => useStore.setState({ unreachable: 'server' }))
      act(() => useStore.getState().navigate('board'))
      expect(screen.getByRole('button', { name: 'Retry connection' })).toBeDefined()
    } finally {
      app.unmount()
      useStore.setState(previous, true)
    }
  })

  it('fills the window with the sign-in screen while the gateway links no server', async () => {
    const previous = useStore.getState()
    useStore.setState({
      route: { name: 'onboarding', params: {} },
      hydrated: true,
      hydrationError: null,
      linkStatus: { server_configured: false, linked: false, addr: '', user: '', repo: '' },
    })
    const app = render(<App />)

    try {
      expect(await screen.findByRole('heading', { level: 1, name: 'Sign in to Cloudfield' })).toBeDefined()
      expect(screen.getByRole('button', { name: 'Sign in with GitHub' })).toBeDefined()
      expect(screen.queryByRole('navigation', { name: 'Cloudfield' })).toBeNull()
      expect(screen.queryByRole('button', { name: 'Back' })).toBeNull()
    } finally {
      app.unmount()
      useStore.setState(previous, true)
    }
  })

  it('puts the required-update gate in place of the connection error the refusal causes', async () => {
    const previous = useStore.getState()
    useStore.setState({ hydrated: false, gatewayRestarting: false, paletteDialog: null })
    const app = render(<App />)

    try {
      act(() =>
        useStore.setState({
          hydrationError: 'workspace.list: this cloudfield is v1.2.3 and the server runs v1.3.0; update this client first',
          updateRequired: {
            message: 'this cloudfield is v1.2.3 and the server runs v1.3.0; update this client first',
            client_version: 'v1.2.3',
            server_version: 'v1.3.0',
            min_client_version: 'v1.3.0',
          },
        }),
      )
      expect(await screen.findByRole('heading', { name: 'Update Cloudfield to keep using this server' })).toBeDefined()
      expect(screen.queryByRole('button', { name: 'Retry connection' })).toBeNull()
    } finally {
      app.unmount()
      useStore.setState(previous, true)
    }
  })

  it('warns before leaving with an unsaved file, without re-rendering on each edit to it', async () => {
    let commits = 0
    await mount(<Profiler id="app" onRender={() => commits++}><App /></Profiler>)
    const leave = () => {
      const event = new Event('beforeunload', { cancelable: true })
      window.dispatchEvent(event)
      return event.defaultPrevented
    }
    expect(leave()).toBe(false)

    act(() => useStore.getState().updateDraft('notes.md', 'a'))
    expect(leave()).toBe(true)
    commits = 0
    act(() => useStore.getState().updateDraft('notes.md', 'ab'))
    expect(commits).toBe(0)

    act(() => useStore.getState().updateDraft('notes.md', ''))
    expect(leave()).toBe(false)
  })
})
