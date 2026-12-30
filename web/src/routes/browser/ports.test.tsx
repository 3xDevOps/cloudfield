import userEvent from '@testing-library/user-event'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { Mock } from 'vitest'
import { api, type LocalForwardStartResult } from '@/lib/api'
import type { DevBrowserPage, DevController, DevPort } from '@/lib/types'
import { BrowserView } from '@/routes/browser'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { useStore } from '@/store'
import { run, serverInfo, workspace } from '@/test/fixtures'
import { refreshForwards } from '@/lib/ports'
import { StubSocket } from '@/test/stub-socket'

const surface = { kind: 'browser' as const, id: 'browser', incarnation: 'browser-1' }
const page: DevBrowserPage = {
  session_id: 'browser-1', page_id: 'page-1', page_revision: 3, viewport_id: 'viewport-1',
  width: 1280, height: 800, url: 'http://localhost:3000/', title: 'App',
}
const vite: DevPort = { port: 5173, address: '::1', process: 'node' }
const served: DevPort = { port: 8000, address: '0.0.0.0', process: 'python3.12' }
const local = { gateway: 'local', methods: ['*'], ws: ['events'], local: ['forward.start'] }
const hosted = { gateway: 'server', methods: ['*'], ws: ['events'] }
let controller: DevController | null
let poll: () => void

const shared = {
  agent: { localControl: true, roomControl: { has_control: true, control_session_id: 'ctl', control_generation: 3 }, steerable: true, controlUnavailable: false } as AgentTerminal,
  agentName: 'Claude',
  onCaptures: () => {},
}

beforeEach(() => {
  StubSocket.install()
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({ clearRect: () => {} } as unknown as CanvasRenderingContext2D)
  const schedule = globalThis.setInterval
  vi.spyOn(globalThis, 'setInterval').mockImplementation((callback, delay) => {
    if (delay === 3000) poll = callback as () => void
    return schedule(callback, delay)
  })
  controller = null
  useStore.getState().upsertRun(run())
  useStore.setState({ workspaces: { [workspace.id]: workspace }, capabilities: local, browserPresets: {}, browserRequests: {} })
  vi.spyOn(api, 'devBrowserStatus').mockResolvedValue({ available: true, running: false, state: 'not_started' })
  vi.spyOn(api, 'devBrowserPages').mockResolvedValue({ pages: [] })
  vi.spyOn(api, 'devControlStatus').mockImplementation(async () => ({ surface, controller }))
  vi.spyOn(api, 'devControlAcquire').mockImplementation(async (params) => {
    controller = { kind: 'member', member_id: 'alice', control_session_id: params.control_session_id, control_generation: 7, connected: true, acquired_at: '2026-09-26T00:00:00Z' }
    return { surface, controller }
  })
  vi.spyOn(api, 'devControlRelease').mockImplementation(async () => { controller = null; return { released: true } })
  vi.spyOn(api, 'devBrowserNavigate').mockImplementation(async (params) => ({ page: { ...page, url: params.url ?? page.url, page_revision: page.page_revision + 1 } }))
  vi.spyOn(api, 'devBrowserOpen').mockImplementation(async (target) => {
    showPage()
    controller = { kind: 'member', control_session_id: target.control_session_id, control_generation: 1, connected: true, acquired_at: '2026-09-26T00:00:00Z' }
    return { page, control: controller }
  })
  vi.spyOn(api, 'devPortList').mockResolvedValue({ ports: [vite, served] })
  vi.spyOn(api, 'localForwardStart').mockImplementation(async (target, port) => ({ target, port, local_port: port, state: 'active' }))
  vi.spyOn(window, 'open').mockReturnValue(null)
})
afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals() })

function showPage() {
  vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: true, running: true, state: 'running', session_id: page.session_id })
  vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [page], selected_page_id: page.page_id })
}
const address = () => screen.getByRole('combobox', { name: 'Address' }) as HTMLInputElement
const listed = () => screen.findByRole('button', { name: 'Open localhost:5173, node' })

describe('before a page is open', () => {
  it('lists the run’s listening ports and opens the one picked', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    const first = await listed()
    expect(screen.getByRole('button', { name: 'Open localhost:8000, python3.12' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Ports, 2 listening' })).toBeDefined()
    fireEvent.click(first)
    await screen.findByLabelText('Shared browser page')
    expect(api.devBrowserOpen).toHaveBeenCalledWith(expect.objectContaining({ run_id: 'run_1', url: 'http://localhost:5173' }))
    expect(api.devPortList).toHaveBeenCalledWith({ run_id: 'run_1' })
    await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Remote browser keyboard')))
  })

  it('offers nothing under the address field, which the pane already lists', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await listed()
    act(() => address().focus())
    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('says that nothing is listening and what to do', async () => {
    vi.mocked(api.devPortList).mockResolvedValue({ ports: [] })
    render(<BrowserView {...shared} runID="run_1" />)
    expect(await screen.findByText(/^Nothing in this session is listening on a port yet\. Start a server in the Terminal, or ask the agent to, and it appears here\./)).toBeDefined()
    expect(screen.getByRole('button', { name: 'Ports' })).toBeDefined()
  })

  it('shows why the ports could not be read', async () => {
    vi.mocked(api.devPortList).mockRejectedValue(new Error('dev.port.list: read the session’s listening ports: exit 1: grep: /proc/net/tcp: Permission denied'))
    render(<BrowserView {...shared} runID="run_1" />)
    expect((await screen.findByRole('alert')).textContent).toBe('dev.port.list: read the session’s listening ports: exit 1: grep: /proc/net/tcp: Permission denied')
    expect(screen.getByRole('heading', { name: 'Open a page' })).toBeDefined()
  })

  it('reads nothing from a server that cannot list ports', async () => {
    useStore.setState({ capabilities: { gateway: 'server', methods: ['dev.browser.status'], ws: [] } })
    render(<BrowserView {...shared} runID="run_1" />)
    expect(await screen.findByText(/^Type an address above and press Enter\./)).toBeDefined()
    expect(screen.queryByRole('button', { name: /^Ports/ })).toBeNull()
    expect(api.devPortList).not.toHaveBeenCalled()
  })

  it('reads the ports again every three seconds, but not while the tab is hidden', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await listed()
    const reads = vi.mocked(api.devPortList).mock.calls.length
    vi.mocked(api.devPortList).mockResolvedValue({ ports: [served] })
    await act(async () => poll())
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Open localhost:5173, node' })).toBeNull())
    expect(screen.getByRole('button', { name: 'Ports, 1 listening' })).toBeDefined()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
    await act(async () => poll())
    expect(api.devPortList).toHaveBeenCalledTimes(reads + 1)
  })
})

describe('opening a port on this computer', () => {
  it('forwards it through the local gateway and links what is forwarded', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await listed()
    fireEvent.click(screen.getByRole('button', { name: 'Open 8000 on this computer' }))
    const link = await screen.findByRole('link', { name: 'http://localhost:8000' })
    expect(link.getAttribute('href')).toBe('http://localhost:8000')
    expect(api.localForwardStart).toHaveBeenCalledWith('run:run_1', 8000)
    expect(window.open).toHaveBeenLastCalledWith('http://localhost:8000', '_blank', 'noopener,noreferrer')
    expect(api.devBrowserOpen).not.toHaveBeenCalled()
  })

  it('links and copies only this session’s mapped website, then stops and restarts by session port', async () => {
    useStore.setState({ capabilities: { ...local, local: ['forward.start', 'forward.site', 'forward.status', 'forward.stop', 'forward.watch'] } })
    const writeText = vi.fn(async () => {})
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
    const mapped = { target: 'run:run_1', port: 5173, local_port: 43100, conns: 1, scheme: 'https' as const }
    const status = vi.spyOn(api, 'localForwardStatus').mockResolvedValue({ forwards: [
      { ...mapped, target: 'run:run_2', local_port: 5173 }, mapped,
    ] })
    vi.spyOn(api, 'localForwardStop').mockImplementation(async (target, port) => {
      status.mockResolvedValue({ forwards: [] })
      return { target, port, state: 'stopped' }
    })
    vi.spyOn(api, 'localForwardSite').mockImplementation(async () => {
      status.mockResolvedValue({ forwards: [{ ...mapped, local_port: 43101 }] })
      return { ...mapped, local_port: 43101, state: 'active' }
    })
    render(<BrowserView {...shared} runID="run_1" />)
    const link = await screen.findByRole('link', { name: 'https://localhost:43100' })
    expect(link.getAttribute('href')).toBe('https://localhost:43100')
    expect(link.getAttribute('target')).toBe('_blank')
    fireEvent.click(screen.getByRole('button', { name: 'Copy https://localhost:43100' }))
    expect(writeText).toHaveBeenCalledWith('https://localhost:43100')
    const toggle = screen.getByRole('switch', { name: /Forward to this computer.*5173/, checked: true })
    fireEvent.click(toggle)
    await waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('false'))
    expect(api.localForwardStop).toHaveBeenCalledWith('run:run_1', 5173)
    expect(link.hasAttribute('href')).toBe(false)
    const disabledCopy = screen.getByRole('button', { name: 'Copy local address for port 5173' })
    expect(disabledCopy.hasAttribute('disabled')).toBe(true)
    fireEvent.click(disabledCopy)
    expect(writeText).toHaveBeenCalledTimes(1)
    fireEvent.click(toggle)
    expect(await screen.findByRole('link', { name: 'https://localhost:43101' })).toBeDefined()
    expect(toggle.getAttribute('aria-checked')).toBe('true')
    expect(api.localForwardSite).toHaveBeenCalledWith('run:run_1', 5173)
    expect(api.localForwardStart).not.toHaveBeenCalled()
  })

  it('keeps the switch on and the local link usable if stopping fails', async () => {
    useStore.setState({ capabilities: { ...local, local: ['forward.site', 'forward.status', 'forward.stop'] } })
    vi.spyOn(api, 'localForwardStatus').mockResolvedValue({ forwards: [{ target: 'run:run_1', port: 5173, local_port: 43100, conns: 0 }] })
    const stop = vi.spyOn(api, 'localForwardStop').mockRejectedValue(new Error('connection lost'))
    render(<BrowserView {...shared} runID="run_1" />)
    const toggle = await screen.findByRole('switch', { name: /5173/, checked: true })
    fireEvent.click(toggle)
    fireEvent.click(toggle)
    expect((await screen.findByRole('alert')).textContent).toBe('connection lost')
    expect(stop).toHaveBeenCalledTimes(1)
    expect(toggle.getAttribute('aria-checked')).toBe('true')
    expect(screen.getByRole('link', { name: 'http://localhost:43100' })).toBeDefined()
  })

  describe('on the desktop', () => {
    const session_id = 'preview-29d9b18d-f7e0-4096-92ef-99a28bd28616'
    const localPage = { ...page, session_id, url: 'http://localhost:5173/draft?theme=dark#note' }
    const site = { target: 'run:run_1', port: 5173, local_port: 41000, scheme: 'http' as const, conns: 1 }
    const other = { ...site, port: 8000, local_port: 41002 }
    const external = () => screen.findByRole('link', { name: 'Open in my browser' })
    const previews = () => StubSocket.opened.filter((socket) => socket.url.includes('/ws/dev/preview'))
    const connected = async () => {
      await waitFor(() => expect(previews()).toHaveLength(1))
      act(() => previews()[0]!.onmessage!({ data: JSON.stringify({ ok: true, session_id }) }))
    }
    beforeEach(() => {
      sessionStorage.clear()
      vi.stubGlobal('cloudfieldDesktop', { platform: 'linux', preview: { command: vi.fn(), onWindowBlur: vi.fn(), onWindowFocus: vi.fn() } })
      useStore.setState({ info: serverInfo, browserOnServer: {}, capabilities: { ...local, ws: ['dev/preview'], local: ['forward.site', 'forward.status', 'forward.stop'] } })
      vi.spyOn(api, 'localForwardStatus').mockResolvedValue({ forwards: [site] })
      vi.mocked(api.devBrowserOpen).mockImplementation(async (request) => {
        const opened = { ...localPage, url: request.url === 'http://localhost:5173/' ? localPage.url : request.url! }
        vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: true, running: true, session_id, state: 'running' })
        vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [opened], selected_page_id: opened.page_id })
        return { page: opened, control: request }
      })
    })

    it('opens the only site by itself, gives the lease back, and keeps the page while its dev server restarts', async () => {
      const status = vi.mocked(api.localForwardStatus)
      render(<BrowserView {...shared} runID="run_1" />)
      await connected()
      expect((await external()).getAttribute('href')).toBe('http://localhost:41000/draft?theme=dark#note')
      await waitFor(() => expect(api.devControlRelease).toHaveBeenCalled())
      status.mockResolvedValue({ forwards: [] })
      act(refreshForwards)
      await screen.findByText(/This site is not forwarded/)
      expect(screen.queryByRole('link', { name: 'Open in my browser' })).toBeNull()
      status.mockResolvedValue({ forwards: [{ ...site, local_port: 41001 }] })
      act(refreshForwards)
      expect((await external()).getAttribute('href')).toBe('http://localhost:41001/draft?theme=dark#note')
      expect(previews()[0]!.closed).toBe(false)
      expect(screen.getByRole('img', { name: 'Runs on this computer' })).toBeDefined()
      expect(api.devBrowserOpen).toHaveBeenCalledTimes(1)
    })

    it('asks which of several sites to open once, then comes back to the one that was open', async () => {
      vi.mocked(api.localForwardStatus).mockResolvedValue({ forwards: [site, other] })
      const first = render(<BrowserView {...shared} runID="run_1" />)
      await screen.findByRole('link', { name: 'http://localhost:41002' })
      expect(previews()).toHaveLength(0)
      fireEvent.click(await listed())
      await connected()
      await external()
      first.unmount()
      StubSocket.install()
      vi.mocked(api.devBrowserOpen).mockClear()
      vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: true, running: false, state: 'not_started' })
      vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [] })
      render(<BrowserView {...shared} runID="run_1" />)
      await connected()
      await waitFor(() => expect(api.devBrowserOpen).toHaveBeenCalledWith(expect.objectContaining({ url: 'http://localhost:5173' })))
    })

    it('brings a page the server browser shows to this computer, unless someone drives it or the member chose the server', async () => {
      const onServer = { ...page, url: 'http://localhost:5173/cart' }
      vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: true, running: true, state: 'running', session_id: page.session_id })
      vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [onServer], selected_page_id: page.page_id })
      useStore.setState({ browserOnServer: { run_1: true } })
      const pinned = render(<BrowserView {...shared} runID="run_1" />)
      await external()
      expect(previews()).toHaveLength(0)
      pinned.unmount()
      useStore.setState({ browserOnServer: {} })
      controller = { kind: 'run_agent', control_session_id: 'agent', control_generation: 4, connected: true, acquired_at: '2026-09-26T00:00:00Z' }
      const driven = render(<BrowserView {...shared} runID="run_1" />)
      await external()
      await screen.findByText('The agent is driving')
      expect(previews()).toHaveLength(0)
      driven.unmount()
      controller = null
      render(<BrowserView {...shared} runID="run_1" />)
      await connected()
      await waitFor(() => expect(api.devBrowserOpen).toHaveBeenCalledWith(expect.objectContaining({ url: onServer.url, session_id })))
    })

    it('waits to hear who drives before it opens anything, and leaves a page the person took over where it is', async () => {
      const onServer = { ...page, url: 'http://localhost:5173/cart' }
      vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: true, running: true, state: 'running', session_id: page.session_id })
      const list = Promise.withResolvers<{ pages: DevBrowserPage[]; selected_page_id: string }>()
      vi.mocked(api.devBrowserPages).mockReturnValueOnce(list.promise)
      controller = { kind: 'run_agent', control_session_id: 'agent', control_generation: 4, connected: true, acquired_at: '2026-09-26T00:00:00Z' }
      const driver = Promise.withResolvers<void>()
      vi.mocked(api.devControlStatus).mockImplementation(async () => {
        await driver.promise
        return { surface, controller }
      })
      render(<BrowserView {...shared} runID="run_1" />)
      await screen.findByRole('link', { name: 'http://localhost:41000' })
      expect(previews()).toHaveLength(0)
      driver.resolve()
      vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [onServer], selected_page_id: page.page_id })
      await act(async () => { list.resolve({ pages: [onServer], selected_page_id: page.page_id }) })
      fireEvent.click(await screen.findByRole('button', { name: 'Take control' }))
      await screen.findByRole('img', { name: 'You are driving' })
      expect(previews()).toHaveLength(0)
    })

    it('opens nothing on a page list that arrives while the driver is still being read', async () => {
      const onServer = { ...page, url: 'http://localhost:5173/cart' }
      vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: true, running: true, state: 'running', session_id: page.session_id })
      vi.mocked(api.devBrowserPages).mockRejectedValueOnce(new Error('connection lost')).mockResolvedValue({ pages: [onServer], selected_page_id: page.page_id })
      const driver = Promise.withResolvers<{ surface: typeof surface; controller: DevController }>()
      vi.mocked(api.devControlStatus).mockReturnValue(driver.promise)
      render(<BrowserView {...shared} runID="run_1" />)
      await screen.findByText('connection lost')
      await waitFor(() => expect(api.devBrowserPages).toHaveBeenCalledTimes(2), { timeout: 3000 })
      expect(previews()).toHaveLength(0)
      await act(async () => { driver.resolve({ surface, controller: { kind: 'run_agent', control_session_id: 'agent', control_generation: 4, connected: true, acquired_at: '2026-09-26T00:00:00Z' } }) })
      await screen.findByText('The agent is driving')
      expect(previews()).toHaveLength(0)
    })

    it('opens the page also when the window loses focus meanwhile', async () => {
      render(<BrowserView {...shared} runID="run_1" />)
      await waitFor(() => expect(previews()).toHaveLength(1))
      const { onWindowBlur } = (window as unknown as { cloudfieldDesktop: { preview: { onWindowBlur: Mock } } }).cloudfieldDesktop.preview
      act(() => onWindowBlur.mock.calls[0]![0]())
      await connected()
      await external()
      await waitFor(() => expect(api.devControlRelease).toHaveBeenCalled())
    })

    it('hosts nothing once the pane closed while its site was being forwarded', async () => {
      vi.mocked(api.localForwardStatus).mockResolvedValue({ forwards: [] })
      const forward = Promise.withResolvers<LocalForwardStartResult>()
      vi.spyOn(api, 'localForwardSite').mockReturnValue(forward.promise)
      const pane = render(<BrowserView {...shared} runID="run_1" />)
      await listed()
      fireEvent.change(address(), { target: { value: 'localhost:4000' } })
      fireEvent.submit(address().closest('form')!)
      await waitFor(() => expect(api.localForwardSite).toHaveBeenCalled())
      pane.unmount()
      await act(async () => { forward.resolve({ target: 'run:run_1', port: 4000, local_port: 4000, state: 'active' }) })
      expect(previews()).toHaveLength(0)
    })

    it('gives way to another driver’s command that overtakes the answer to its own release', async () => {
      const released = Promise.withResolvers<{ released: boolean }>()
      vi.mocked(api.devControlRelease).mockReturnValue(released.promise)
      render(<BrowserView {...shared} runID="run_1" />)
      await connected()
      await external()
      await waitFor(() => expect(api.devControlRelease).toHaveBeenCalled())
      controller = { kind: 'run_agent', control_session_id: 'agent', control_generation: 9, connected: true, acquired_at: '2026-09-26T00:00:00Z' }
      act(() => previews()[0]!.onmessage!({ data: JSON.stringify({ id: 1, request: { session_id, operation: 'click', page_id: 'gone' } }) }))
      await screen.findByText('The agent is driving', undefined, { timeout: 900 })
      released.resolve({ released: true })
    })

    it('gives way to another driver’s first command also while it still believes it holds the lease', async () => {
      render(<BrowserView {...shared} runID="run_1" />)
      await connected()
      await external()
      await waitFor(() => expect(api.devControlRelease).toHaveBeenCalled())
      fireEvent.focusIn(address())
      fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
      await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalled())
      await waitFor(() => expect(screen.getByRole('button', { name: 'Reload' })).toBeDefined())
      controller = { kind: 'run_agent', control_session_id: 'agent', control_generation: 9, connected: true, acquired_at: '2026-09-26T00:00:00Z' }
      act(() => previews()[0]!.onmessage!({ data: JSON.stringify({ id: 1, request: { session_id, operation: 'click', page_id: 'gone' } }) }))
      await screen.findByText('The agent is driving', undefined, { timeout: 900 })
    })

    it('forwards a site typed before it was found, and offers the server browser for an outside address', async () => {
      vi.mocked(api.localForwardStatus).mockResolvedValue({ forwards: [] })
      const forward = vi.spyOn(api, 'localForwardSite').mockResolvedValue({ target: 'run:run_1', port: 4000, local_port: 4000, state: 'active' })
      render(<BrowserView {...shared} runID="run_1" />)
      await listed()
      const go = (typed: string) => {
        fireEvent.change(address(), { target: { value: typed } })
        fireEvent.submit(address().closest('form')!)
      }
      go('localhost:4000')
      await connected()
      expect(forward).toHaveBeenCalledWith('run:run_1', 4000, true)
      await waitFor(() => expect(address().value).toBe('http://localhost:4000'))
      go('example.com')
      fireEvent.click(await screen.findByRole('button', { name: 'Open in the server browser' }))
      expect(useStore.getState().browserOnServer).toEqual({ run_1: true })
      expect(previews()[0]!.closed).toBe(true)
    })
  })

  it('keeps the sandbox interface address when opening a forwarded site in the server browser', async () => {
    useStore.setState({ capabilities: { ...local, local: ['forward.site', 'forward.status', 'forward.stop'] } })
    vi.mocked(api.devPortList).mockResolvedValue({ ports: [{ ...served, address: '172.17.0.2' }] })
    vi.spyOn(api, 'localForwardStatus').mockResolvedValue({ forwards: [{ target: 'run:run_1', port: 8000, local_port: 48111, scheme: 'http', conns: 0 }] })
    render(<BrowserView {...shared} runID="run_1" />)
    await screen.findByRole('link', { name: 'http://localhost:48111' })
    fireEvent.click(screen.getByRole('button', { name: 'Open 172.17.0.2:8000, python3.12' }))
    await waitFor(() => expect(api.devBrowserOpen).toHaveBeenCalledWith(expect.objectContaining({ url: 'http://172.17.0.2:8000' })))
  })

  it('names the address of a port only the run can reach instead of forwarding it', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await listed()
    fireEvent.click(screen.getByRole('button', { name: 'Open 5173 on this computer' }))
    expect(screen.getByRole('status').textContent).toBe('Port 5173 is bound to ::1 inside the session, so only the session can reach it. Start the server on 0.0.0.0 to open it on this computer.')
    expect(api.localForwardStart).not.toHaveBeenCalled()
    expect(window.open).not.toHaveBeenCalled()
  })

  it('keeps the gateway’s refusal', async () => {
    vi.mocked(api.localForwardStart).mockRejectedValue(new Error('localops: listen on 127.0.0.1:8000: bind: address already in use'))
    render(<BrowserView {...shared} runID="run_1" />)
    await listed()
    fireEvent.click(screen.getByRole('button', { name: 'Open 8000 on this computer' }))
    expect((await screen.findByRole('alert')).textContent).toBe('localops: listen on 127.0.0.1:8000: bind: address already in use')
  })

  it('shows the cloudfield forward command where the dashboard is served by the server', async () => {
    useStore.setState({ capabilities: hosted })
    const writeText = vi.fn(async () => {})
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
    render(<BrowserView {...shared} runID="run_1" />)
    await listed()
    fireEvent.click(screen.getByRole('button', { name: 'Open 8000 on your own computer' }))
    expect(screen.getByRole('status').textContent).toContain('cloudfield forward run_1 8000')
    fireEvent.click(screen.getByRole('button', { name: 'Copy the command' }))
    expect(writeText).toHaveBeenCalledWith('cloudfield forward run_1 8000')
    expect(api.localForwardStart).not.toHaveBeenCalled()
  })
})

describe('with a page open', () => {
  beforeEach(showPage)

  it('offers the ports under the pressed address field and navigates to the one chosen', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await screen.findByLabelText('Shared browser page')
    await screen.findByRole('button', { name: 'Ports, 2 listening' })
    act(() => address().focus())
    // The pane focuses the field as it opens: that alone puts no list over the page.
    expect(screen.queryByRole('listbox')).toBeNull()
    fireEvent.mouseDown(address())
    const offers = within(screen.getByRole('listbox', { name: 'Listening ports' })).getAllByRole('option')
    expect(offers.map((offer) => offer.textContent)).toEqual(['localhost:5173node', 'localhost:8000python3.12'])
    fireEvent.keyDown(address(), { key: 'ArrowDown' })
    fireEvent.keyDown(address(), { key: 'ArrowDown' })
    expect(address().getAttribute('aria-activedescendant')).toBe(offers[1]!.id)
    fireEvent.keyDown(address(), { key: 'Enter' })
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ direction: 'url', url: 'http://localhost:8000' })))
    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('narrows the offers to what is typed and drops them with Escape', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await screen.findByRole('button', { name: 'Ports, 2 listening' })
    act(() => address().focus())
    fireEvent.change(address(), { target: { value: 'localhost:80' } })
    expect(screen.getAllByRole('option').map((offer) => offer.textContent)).toEqual(['localhost:8000python3.12'])
    fireEvent.change(address(), { target: { value: 'example.com' } })
    expect(screen.queryByRole('listbox')).toBeNull()
    fireEvent.change(address(), { target: { value: '' } })
    expect(screen.getAllByRole('option')).toHaveLength(2)
    fireEvent.keyDown(address(), { key: 'Escape' })
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(address().value).toBe(page.url)
  })

  it('navigates to a port pressed in the offers without taking focus from the field', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await screen.findByRole('button', { name: 'Ports, 2 listening' })
    await userEvent.click(address())
    const offer = screen.getByRole('option', { name: /localhost:5173/ })
    expect(fireEvent.mouseDown(offer)).toBe(false)
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ url: 'http://localhost:5173' })))
  })

  it('lists them behind the toolbar’s count and navigates to the one picked', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    fireEvent.click(await screen.findByRole('button', { name: 'Ports, 2 listening' }))
    const list = await screen.findByRole('dialog')
    expect(list.hasAttribute('data-browser')).toBe(true)
    fireEvent.click(within(list).getByRole('button', { name: 'Open localhost:8000, python3.12' }))
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ url: 'http://localhost:8000' })))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Remote browser keyboard')))
  })

  it('keeps the count in a pane narrower than 380px, where Forward moves into Browser actions', async () => {
    vi.stubGlobal('ResizeObserver', class {
      constructor(private readonly report: ResizeObserverCallback) {}
      observe(target: Element) {
        this.report([{ target, contentRect: { width: 356, height: 600 } } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
      }
      unobserve() {}
      disconnect() {}
    })
    render(<BrowserView {...shared} runID="run_1" />)
    await screen.findByLabelText('Shared browser page')
    const toolbar = within(screen.getByRole('toolbar', { name: 'Browser' }))
    expect(toolbar.getByRole('button', { name: 'Ports, 2 listening' })).toBeDefined()
    expect(toolbar.queryByRole('button', { name: 'Forward' })).toBeNull()
    expect(address().value).toBe('localhost:3000/')
    act(() => address().focus())
    expect(address().value).toBe(page.url)
    expect(address().selectionEnd).toBe(page.url.length)
    act(() => address().blur())
    fireEvent.pointerDown(toolbar.getByRole('button', { name: 'Browser actions' }), { button: 0, ctrlKey: false })
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Forward' }))
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ direction: 'forward' })))
  })
})
