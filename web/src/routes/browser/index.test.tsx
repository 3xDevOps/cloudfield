import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { api, ApiError, codeConflict } from '@/lib/api'
import type { DevBrowserCloseResult, DevBrowserPage, DevControlAcquireResult, DevController } from '@/lib/types'
import { BrowserView } from '@/routes/browser'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { useStore } from '@/store'
import { alice, run, serverInfo, workspace } from '@/test/fixtures'
import { StubSocket } from '@/test/stub-socket'

const surface = { kind: 'browser' as const, id: 'browser', incarnation: 'browser-1' }
let controller: DevController | null
let poll: () => void
const page: DevBrowserPage = {
  session_id: 'browser-1', page_id: 'page-1', page_revision: 3, viewport_id: 'viewport-1',
  width: 1280, height: 800, url: 'http://localhost:3000/', title: 'App',
}
const shared = {
  agent: { localControl: true, roomControl: { has_control: true, control_session_id: 'ctl', control_generation: 3 }, steerable: true, controlUnavailable: false } as AgentTerminal,
  agentName: 'Claude',
  onCaptures: () => {},
}
const peer: DevController = { kind: 'member', member_id: 'peer', control_session_id: 'peer-tab', control_generation: 9, connected: true, acquired_at: '2026-09-26T00:00:00Z' }

beforeEach(() => {
  StubSocket.install()
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({ clearRect: () => {} } as unknown as CanvasRenderingContext2D)
  const schedule = globalThis.setInterval
  vi.spyOn(globalThis, 'setInterval').mockImplementation((callback, delay) => {
    if (delay === 1500) poll = callback as () => void
    return schedule(callback, delay)
  })
  controller = null
  useStore.getState().upsertRun(run())
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    members: { peer: { id: 'peer', display_name: 'Pat', color: '#000', role: 'collaborator' } },
    browserPresets: {},
    browserRequests: {},
  })
  vi.spyOn(api, 'devBrowserStatus').mockResolvedValue({ available: true, running: true, state: 'running', session_id: surface.incarnation })
  vi.spyOn(api, 'devBrowserPages').mockResolvedValue({ pages: [page], selected_page_id: page.page_id })
  vi.spyOn(api, 'devControlStatus').mockImplementation(async () => ({ surface, controller }))
  vi.spyOn(api, 'devControlAcquire').mockImplementation(async (params) => {
    controller = { kind: 'member', member_id: 'alice', control_session_id: params.control_session_id, control_generation: 7, connected: true, acquired_at: '2026-09-26T00:00:00Z' }
    return { surface, controller }
  })
  vi.spyOn(api, 'devControlRelease').mockImplementation(async () => { controller = null; return { released: true } })
  vi.spyOn(api, 'devBrowserConsole').mockResolvedValue({ entries: [], next: 0, missing_cursor: false, truncated: false })
  vi.spyOn(api, 'devBrowserNetwork').mockResolvedValue({ entries: [], next: 0, missing_cursor: false, truncated: false })
  vi.spyOn(api, 'devBrowserNavigate').mockImplementation(async (params) => ({ page: { ...page, url: params.url ?? page.url, page_revision: page.page_revision + 1 } }))
})
afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals() })

const address = () => screen.getByRole('combobox', { name: 'Address' }) as HTMLInputElement
const ready = () => screen.findByLabelText('Shared browser page')
function submit(typed: string) {
  act(() => address().focus())
  fireEvent.change(address(), { target: { value: typed } })
  fireEvent.submit(address().closest('form')!)
}
async function menu(name: string) {
  screen.getByRole('button', { name }).focus()
  await userEvent.keyboard('{Enter}')
  return within(await screen.findByRole('menu'))
}

describe('the first page', () => {
  beforeEach(() => {
    vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: true, running: false, state: 'not_started' })
    vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [] })
  })

  it('is opened from the address bar, which has focus and adds the scheme', async () => {
    const open = vi.spyOn(api, 'devBrowserOpen').mockImplementation(async (target) => {
      vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: true, running: true, state: 'running', session_id: page.session_id })
      vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [page], selected_page_id: page.page_id })
      controller = { kind: 'member', control_session_id: target.control_session_id, control_generation: 1, connected: true, acquired_at: '2026-09-26T00:00:00Z' }
      return { page, control: controller }
    })
    render(<BrowserView {...shared} runID="run_1" />)
    expect(await screen.findByRole('heading', { name: 'Open a page' })).toBeDefined()
    await waitFor(() => expect(document.activeElement).toBe(address()))
    expect(api.devBrowserOpen).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: 'Take control' })).toBeNull()
    submit('localhost:3000')
    expect(await screen.findByText('Starting the browser')).toBeDefined()
    await ready()
    expect(open).toHaveBeenCalledWith(expect.objectContaining({ run_id: 'run_1', url: 'http://localhost:3000', control_generation: 0, session_id: undefined }))
    expect(screen.getByRole('img', { name: 'You are driving' })).toBeDefined()
    expect(api.devControlAcquire).not.toHaveBeenCalled()
  })

  it('navigates to an address entered while the first page was still opening', async () => {
    const first = Promise.withResolvers<{ page: DevBrowserPage; control: { control_session_id: string; control_generation: number } }>()
    const open = vi.spyOn(api, 'devBrowserOpen').mockReturnValue(first.promise)
    render(<BrowserView {...shared} runID="run_1" />)
    await screen.findByRole('heading', { name: 'Open a page' })
    submit('localhost:3000')
    await waitFor(() => expect(open).toHaveBeenCalledTimes(1))
    submit('localhost:5173')
    const session = open.mock.calls[0][0].control_session_id
    vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: true, running: true, state: 'running', session_id: page.session_id })
    vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [page], selected_page_id: page.page_id })
    controller = { kind: 'member', control_session_id: session, control_generation: 1, connected: true, acquired_at: '2026-09-26T00:00:00Z' }
    await act(async () => { first.resolve({ page, control: { control_session_id: session, control_generation: 1 } }) })
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({
      url: 'http://localhost:5173', session_id: page.session_id, page_id: page.page_id, control_generation: 1,
    })))
    expect(open).toHaveBeenCalledTimes(1)
  })

  it('gives the lease back when the first page opens after focus moved elsewhere', async () => {
    const composer = document.body.appendChild(document.createElement('textarea'))
    const first = Promise.withResolvers<{ page: DevBrowserPage; control: { control_session_id: string; control_generation: number } }>()
    const open = vi.spyOn(api, 'devBrowserOpen').mockReturnValue(first.promise)
    render(<BrowserView {...shared} runID="run_1" />)
    await screen.findByRole('heading', { name: 'Open a page' })
    submit('localhost:3000')
    await waitFor(() => expect(open).toHaveBeenCalledTimes(1))
    act(() => composer.focus())
    const session = open.mock.calls[0][0].control_session_id
    vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: true, running: true, state: 'running', session_id: page.session_id })
    vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [page], selected_page_id: page.page_id })
    await act(async () => { first.resolve({ page, control: { control_session_id: session, control_generation: 1 } }) })
    await waitFor(() => expect(api.devControlRelease).toHaveBeenCalledWith({ run_id: 'run_1', surface, control_session_id: session, control_generation: 1 }))
    await ready()
    expect(screen.queryByRole('img', { name: 'You are driving' })).toBeNull()
    expect(document.activeElement).toBe(composer)
    composer.remove()
  })

  it('shows why the server cannot run a browser', async () => {
    vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: false, running: false, state: 'unavailable', reason: 'browser: image is not present on this server' })
    render(<BrowserView {...shared} runID="run_1" />)
    expect(await screen.findByRole('heading', { name: 'Browser unavailable' })).toBeDefined()
    expect(screen.getByRole('alert').textContent).toBe('browser: image is not present on this server')
    expect(address().disabled).toBe(true)
  })

  it('shows a status read that fails', async () => {
    vi.mocked(api.devBrowserStatus).mockRejectedValue(new Error('dev.browser.status: scheduler: the session has no live environment'))
    render(<BrowserView {...shared} runID="run_1" />)
    expect((await screen.findByRole('alert')).textContent).toBe('dev.browser.status: scheduler: the session has no live environment')
  })
})

describe('control', () => {
  it('takes a free lease for a toolbar action without asking', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    expect(screen.queryByRole('button', { name: 'Take control' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({
      direction: 'reload', page_id: page.page_id, page_revision: page.page_revision, control_generation: 7,
    })))
    expect(api.devControlAcquire).toHaveBeenCalledWith(expect.objectContaining({ surface, takeover: false, expected_generation: 0 }))
    expect(await screen.findByRole('img', { name: 'You are driving' })).toBeDefined()
  })

  it('names the driver, blocks without taking over, and takes over when asked', async () => {
    controller = peer
    render(<BrowserView {...shared} runID="run_1" />)
    expect(await screen.findByText('Pat is driving')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    submit('localhost:8080')
    expect(await screen.findByText('Pat is driving. Take control to use the page.')).toBeDefined()
    expect(api.devControlAcquire).not.toHaveBeenCalled()
    expect(api.devBrowserNavigate).not.toHaveBeenCalled()
    expect(address().value).toBe('localhost:8080')
    fireEvent.click(screen.getByRole('button', { name: 'Take control' }))
    await waitFor(() => expect(api.devControlAcquire).toHaveBeenCalledWith(expect.objectContaining({ takeover: true, expected_generation: 9 })))
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Take control' })).toBeNull())
  })

  it('says the agent is driving', async () => {
    controller = { ...peer, kind: 'run_agent', member_id: undefined, run_id: 'run_1' }
    render(<BrowserView {...shared} runID="run_1" />)
    expect(await screen.findByText('The agent is driving')).toBeDefined()
  })

  it("says the Assistant is driving, whoever's Assistant it is", async () => {
    controller = { ...peer, kind: 'assistant', control_session_id: 'card_drive' }
    render(<BrowserView {...shared} runID="run_1" />)
    expect(await screen.findByText('The Assistant is driving')).toBeDefined()
    expect(screen.getByRole('button', { name: 'Take control' })).toBeDefined()
  })

  it('says the Assistant is driving at once while its step holds the page list', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    controller = { ...peer, kind: 'assistant', control_session_id: 'card_drive' }
    vi.mocked(api.devBrowserPages).mockImplementation(() => new Promise(() => {}))
    act(() => poll())
    expect(await screen.findByText('The Assistant is driving')).toBeDefined()
  })

  it('offers Take control in a Browser opened while the Assistant’s step holds the page list', async () => {
    controller = { ...peer, kind: 'assistant', control_session_id: 'card_drive' }
    vi.mocked(api.devBrowserPages).mockImplementation(() => new Promise(() => {}))
    render(<BrowserView {...shared} runID="run_1" />)
    expect(await screen.findByText('The Assistant is driving')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Take control' }))
    await waitFor(() => expect(api.devControlAcquire).toHaveBeenCalledWith(expect.objectContaining({ surface, takeover: true, expected_generation: 9 })))
  })

  it('marks a page that is still loading, while someone else drives it', async () => {
    controller = { ...peer, kind: 'assistant', control_session_id: 'card_drive' }
    vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [{ ...page, loading: true }], selected_page_id: page.page_id })
    render(<BrowserView {...shared} runID="run_1" />)
    expect(await screen.findByRole('status', { name: 'Page loading' })).toBeDefined()
    vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [page], selected_page_id: page.page_id })
    act(() => poll())
    await waitFor(() => expect(screen.queryByRole('status', { name: 'Page loading' })).toBeNull())
  })

  it('marks the page loading while the person’s own navigate loads it', async () => {
    const load = Promise.withResolvers<{ page: DevBrowserPage }>()
    vi.mocked(api.devBrowserNavigate).mockReturnValue(load.promise)
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    submit('localhost:8080')
    expect(await screen.findByRole('status', { name: 'Page loading' })).toBeDefined()
    await act(async () => { load.resolve({ page: { ...page, url: 'http://localhost:8080/', page_revision: page.page_revision + 1 } }) })
    await waitFor(() => expect(screen.queryByRole('status', { name: 'Page loading' })).toBeNull())
  })

  it('says a takeover waits for the loading page, takes no second press, and then drives', async () => {
    controller = { ...peer, kind: 'assistant', control_session_id: 'card_drive' }
    vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [{ ...page, loading: true }], selected_page_id: page.page_id })
    let land: () => void = () => {}
    vi.mocked(api.devControlAcquire).mockImplementation((params) => new Promise((resolve) => {
      land = () => {
        controller = { kind: 'member', member_id: 'alice', control_session_id: params.control_session_id, control_generation: 10, connected: true, acquired_at: '2026-09-26T00:00:00Z' }
        resolve({ surface, controller })
      }
    }))
    render(<BrowserView {...shared} runID="run_1" />)
    await screen.findByRole('status', { name: 'Page loading' })
    fireEvent.click(screen.getByRole('button', { name: 'Take control' }))
    const waiting = await screen.findByRole('button', { name: 'Taking control when the page finishes loading' })
    expect(waiting.getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(waiting)
    expect(api.devControlAcquire).toHaveBeenCalledTimes(1)
    vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [page], selected_page_id: page.page_id })
    act(() => land())
    expect(await screen.findByRole('img', { name: 'You are driving' })).toBeDefined()
    expect(screen.queryByRole('button', { name: /Taking control|Take control/ })).toBeNull()
  })

  describe('Stop steps', () => {
    const steps = (state: 'approved' | 'running' | 'pending', runID = 'run_1', action = 'browser_steps') => ({
      id: 'card_drive', method: 'daily.drive', summary: 'Open the login page', params: { action, run_id: runID }, created_at: '', expires_at: '', state,
    })
    const yours: DevController = { ...peer, kind: 'assistant', member_id: alice.id, control_session_id: 'card_drive' }
    beforeEach(() => {
      useStore.setState({ info: serverInfo, assistantConfirmations: [steps('running')] })
      vi.spyOn(api, 'dailyDriveStop').mockResolvedValue({ stopped: true })
    })

    it('shows beside a takeover waiting for the page, and stops the steps of the card that holds the page', async () => {
      controller = yours
      vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [{ ...page, loading: true }], selected_page_id: page.page_id })
      vi.mocked(api.devControlAcquire).mockImplementation(() => new Promise(() => {}))
      render(<BrowserView {...shared} runID="run_1" />)
      await screen.findByRole('status', { name: 'Page loading' })
      fireEvent.click(screen.getByRole('button', { name: 'Take control' }))
      await screen.findByRole('button', { name: 'Taking control when the page finishes loading' })
      // The waiting words are long, so on a phone Stop steps wraps under them instead of running off the screen.
      expect(screen.getByRole('button', { name: 'Stop steps' }).parentElement!.className).toContain('flex-wrap')
      fireEvent.click(screen.getByRole('button', { name: 'Stop steps' }))
      expect(await screen.findByText('Stopping before the next step.')).toBeDefined()
      expect(api.dailyDriveStop).toHaveBeenCalledWith('card_drive')
      expect(screen.getByRole('button', { name: 'Stop steps' }).getAttribute('aria-disabled')).toBe('true')
    })

    /** Take control pressed while the page loads, then Stop steps; the takeover is refused as stale once `then` holds the page. */
    async function stopThenStale(then: DevController | null) {
      controller = yours
      vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [{ ...page, loading: true }], selected_page_id: page.page_id })
      const acquired = vi.mocked(api.devControlAcquire).getMockImplementation()!
      let refuse: () => void = () => {}
      vi.mocked(api.devControlAcquire).mockImplementationOnce(() => new Promise((_, reject) => {
        refuse = () => {
          controller = then
          reject(new ApiError(409, 'dev.control.acquire: control: stale lease', codeConflict))
        }
      })).mockImplementation(acquired)
      render(<BrowserView {...shared} runID="run_1" />)
      await screen.findByRole('status', { name: 'Page loading' })
      fireEvent.click(screen.getByRole('button', { name: 'Take control' }))
      await screen.findByRole('button', { name: 'Taking control when the page finishes loading' })
      fireEvent.click(screen.getByRole('button', { name: 'Stop steps' }))
      expect(await screen.findByText('Stopping before the next step.')).toBeDefined()
      vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [page], selected_page_id: page.page_id })
      await act(async () => refuse())
    }

    it('a takeover waiting when Stop steps frees the page takes it, and Stop steps still says what it did', async () => {
      await stopThenStale(null)
      expect(await screen.findByRole('img', { name: 'You are driving' })).toBeDefined()
      expect(api.devControlAcquire).toHaveBeenLastCalledWith(expect.objectContaining({ takeover: false, expected_generation: 0 }))
      expect(screen.getByText('Stopping before the next step.')).toBeDefined()
      expect(screen.queryByRole('alert')).toBeNull()
    })

    it('a takeover refused because another member took the page names them and offers Take control again', async () => {
      await stopThenStale({ ...peer, control_generation: 11 })
      expect(await screen.findByText('Pat is driving')).toBeDefined()
      expect(screen.getByRole('button', { name: 'Take control' }).getAttribute('aria-disabled')).toBeNull()
      expect(screen.getByText('Stopping before the next step.')).toBeDefined()
      expect(screen.queryByRole('alert')).toBeNull()
      expect(api.devControlAcquire).toHaveBeenCalledTimes(1)
    })

    it('a takeover refused because the Assistant holds the page again shows it driving, with Take control', async () => {
      await stopThenStale({ ...yours, control_generation: 12 })
      await waitFor(() => expect(screen.getByRole('button', { name: 'Take control' }).getAttribute('aria-disabled')).toBeNull())
      expect(screen.getByText('The Assistant is driving')).toBeDefined()
      expect(screen.getByText('Stopping before the next step.')).toBeDefined()
      expect(screen.queryByRole('alert')).toBeNull()
      expect(api.devControlAcquire).toHaveBeenCalledTimes(1)
    })

    it('says what Stop steps did until its card ends', async () => {
      controller = yours
      render(<BrowserView {...shared} runID="run_1" />)
      fireEvent.click(await screen.findByRole('button', { name: 'Stop steps' }))
      expect(await screen.findByText('Stopping before the next step.')).toBeDefined()
      act(() => useStore.setState({ assistantConfirmations: [] }))
      expect(screen.queryByText('Stopping before the next step.')).toBeNull()
    })

    it("shows the server's refusal", async () => {
      controller = yours
      vi.mocked(api.dailyDriveStop).mockRejectedValue(new Error("daily.drive.stop: only you press a card's Stop steps, in the Cloudfield app"))
      render(<BrowserView {...shared} runID="run_1" />)
      fireEvent.click(await screen.findByRole('button', { name: 'Stop steps' }))
      expect((await screen.findByRole('alert')).textContent).toContain("daily.drive.stop: only you press a card's Stop steps, in the Cloudfield app")
    })

    it("is not offered for another member's Assistant", async () => {
      controller = { ...peer, kind: 'assistant', control_session_id: 'card_drive' }
      render(<BrowserView {...shared} runID="run_1" />)
      expect(await screen.findByRole('button', { name: 'Take control' })).toBeDefined()
      expect(screen.queryByRole('button', { name: 'Stop steps' })).toBeNull()
    })

    it('is not offered without a card running browser steps on this session', async () => {
      controller = yours
      for (const card of [steps('pending'), steps('running', 'run_other'), steps('running', 'run_1', 'terminal_steps')]) {
        useStore.setState({ assistantConfirmations: [card] })
        const view = render(<BrowserView {...shared} runID="run_1" />)
        expect(await screen.findByRole('button', { name: 'Take control' })).toBeDefined()
        expect(screen.queryByRole('button', { name: 'Stop steps' })).toBeNull()
        view.unmount()
      }
    })
  })

  it('says the Assistant is driving at once while its step holds the browser status', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    controller = { ...peer, kind: 'assistant', control_session_id: 'card_drive' }
    vi.mocked(api.devBrowserStatus).mockImplementation(() => new Promise(() => {}))
    act(() => poll())
    expect(await screen.findByText('The Assistant is driving')).toBeDefined()
  })

  it('gives the lease up on window blur and takes it back with the next action', async () => {
    const view = render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    await screen.findByRole('img', { name: 'You are driving' })
    const held = controller!
    fireEvent.focus(screen.getByRole('button', { name: 'Back' }))
    expect(api.devControlRelease).not.toHaveBeenCalled()
    fireEvent.blur(window)
    await waitFor(() => expect(api.devControlRelease).toHaveBeenCalledWith({
      run_id: 'run_1', surface, control_session_id: held.control_session_id, control_generation: held.control_generation,
    }))
    expect(screen.queryByRole('button', { name: 'Take control' })).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
    fireEvent.focus(window)
    fireEvent.click(screen.getByRole('button', { name: 'Back' }))
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ direction: 'back' })))
    expect(api.devControlAcquire).toHaveBeenCalledTimes(2)
    view.unmount()
    await waitFor(() => expect(api.devControlRelease).toHaveBeenCalledTimes(2))
  })

  it('gives the lease up when focus or a key lands elsewhere in the dashboard, but not in its own menu', async () => {
    const composer = document.body.appendChild(document.createElement('textarea'))
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    await screen.findByRole('img', { name: 'You are driving' })
    await menu('Browser actions')
    await userEvent.keyboard('{Escape}')
    expect(api.devControlRelease).not.toHaveBeenCalled()

    act(() => composer.focus())
    await waitFor(() => expect(api.devControlRelease).toHaveBeenCalledTimes(1))
    expect(screen.queryByRole('img', { name: 'You are driving' })).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
    fireEvent.keyDown(composer, { key: 'a' })
    expect(api.devControlRelease).toHaveBeenCalledTimes(1)

    fireEvent.click(screen.getByRole('button', { name: 'Back' }))
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ direction: 'back' })))
    expect(api.devControlAcquire).toHaveBeenCalledTimes(2)
    composer.remove()
  })

  it('gives the lease up when focus lands in the Assistant, also as a dialog, but not in another dialog or menu', async () => {
    const other = document.body.appendChild(document.createElement('div'))
    other.setAttribute('role', 'dialog')
    const otherButton = other.appendChild(document.createElement('button'))
    const menu = document.body.appendChild(document.createElement('div'))
    menu.setAttribute('role', 'menu')
    const menuButton = menu.appendChild(document.createElement('button'))
    const sheet = document.body.appendChild(document.createElement('div'))
    sheet.id = 'assistant'
    sheet.setAttribute('role', 'dialog')
    const approve = sheet.appendChild(document.createElement('button'))
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    await screen.findByRole('img', { name: 'You are driving' })
    const held = controller!
    act(() => otherButton.focus())
    act(() => menuButton.focus())
    expect(api.devControlRelease).not.toHaveBeenCalled()
    act(() => approve.focus())
    await waitFor(() => expect(api.devControlRelease).toHaveBeenCalledWith({
      run_id: 'run_1', surface, control_session_id: held.control_session_id, control_generation: held.control_generation,
    }))
    for (const element of [other, menu, sheet]) element.remove()
  })

  it('gives the lease up on a press in the Assistant that moves no focus, as in Safari', async () => {
    const sheet = document.body.appendChild(document.createElement('aside'))
    sheet.id = 'assistant'
    const approve = sheet.appendChild(document.createElement('button'))
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    await screen.findByRole('img', { name: 'You are driving' })
    fireEvent.pointerDown(approve)
    await waitFor(() => expect(api.devControlRelease).toHaveBeenCalledTimes(1))
    sheet.remove()
  })

  it('does not release another controller when a denied watcher loses focus or detaches', async () => {
    controller = peer
    vi.mocked(api.devControlAcquire).mockRejectedValue(new Error('Control is held by another member'))
    const view = render(<BrowserView {...shared} runID="run_1" />)
    fireEvent.click(await screen.findByRole('button', { name: 'Take control' }))
    expect((await screen.findByRole('alert')).textContent).toBe('Control is held by another member')
    fireEvent.blur(window)
    view.unmount()
    expect(api.devControlRelease).not.toHaveBeenCalled()
  })

  it('releases an acquisition that completes after local focus was lost', async () => {
    let finish!: (value: DevControlAcquireResult) => void
    const pending = new Promise<DevControlAcquireResult>((resolve) => { finish = resolve })
    vi.mocked(api.devControlAcquire).mockReturnValueOnce(pending)
    const view = render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    await waitFor(() => expect(api.devControlAcquire).toHaveBeenCalled())
    const session = vi.mocked(api.devControlAcquire).mock.calls[0][0].control_session_id
    fireEvent.blur(window)
    await act(async () => {
      finish({ surface, controller: { kind: 'member', control_session_id: session, control_generation: 11, connected: true, acquired_at: '2026-09-26T00:00:00Z' } })
      await pending
    })
    expect(api.devControlRelease).toHaveBeenCalledWith({ run_id: 'run_1', surface, control_session_id: session, control_generation: 11 })
    expect(api.devBrowserNavigate).not.toHaveBeenCalled()
    view.unmount()
  })

  it('finishes an action whose lease arrives after focus moved elsewhere, then gives the lease back', async () => {
    const composer = document.body.appendChild(document.createElement('textarea'))
    const taking = Promise.withResolvers<DevControlAcquireResult>()
    vi.mocked(api.devControlAcquire).mockReturnValueOnce(taking.promise)
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    await waitFor(() => expect(api.devControlAcquire).toHaveBeenCalled())
    const session = vi.mocked(api.devControlAcquire).mock.calls[0][0].control_session_id
    act(() => composer.focus())
    await act(async () => {
      taking.resolve({ surface, controller: { kind: 'member', control_session_id: session, control_generation: 11, connected: true, acquired_at: '2026-09-26T00:00:00Z' } })
    })
    await waitFor(() => expect(api.devControlRelease).toHaveBeenCalledWith({ run_id: 'run_1', surface, control_session_id: session, control_generation: 11 }))
    expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ direction: 'reload', control_generation: 11 }))
    expect(vi.mocked(api.devBrowserNavigate).mock.invocationCallOrder[0]).toBeLessThan(vi.mocked(api.devControlRelease).mock.invocationCallOrder[0])
    expect(screen.queryByRole('img', { name: 'You are driving' })).toBeNull()
    composer.remove()
  })

  it('gives straight back a lease that no action is waiting for when it arrives after focus moved elsewhere', async () => {
    const composer = document.body.appendChild(document.createElement('textarea'))
    const taking = Promise.withResolvers<DevControlAcquireResult>()
    vi.mocked(api.devControlAcquire).mockReturnValueOnce(taking.promise)
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click((await menu('Viewport')).getByRole('menuitemradio', { name: /Phone/ }))
    await waitFor(() => expect(api.devControlAcquire).toHaveBeenCalled())
    const session = vi.mocked(api.devControlAcquire).mock.calls[0][0].control_session_id
    act(() => composer.focus())
    await act(async () => {
      taking.resolve({ surface, controller: { kind: 'member', control_session_id: session, control_generation: 11, connected: true, acquired_at: '2026-09-26T00:00:00Z' } })
    })
    await waitFor(() => expect(api.devControlRelease).toHaveBeenCalledWith({ run_id: 'run_1', surface, control_session_id: session, control_generation: 11 }))
    expect(useStore.getState().browserPresets).toEqual({})
    expect(screen.queryByRole('img', { name: 'You are driving' })).toBeNull()
    composer.remove()
  })

  it('keeps the lease of an action that a press or a wheel in the Browser came before, with the keyboard elsewhere', async () => {
    const composer = document.body.appendChild(document.createElement('textarea'))
    render(<BrowserView {...shared} runID="run_1" />)
    const canvas = await ready()
    act(() => composer.focus())
    for (const use of ['pointerdown', 'wheel']) {
      fireEvent.keyDown(composer, { key: 'a' })
      await waitFor(() => expect(screen.queryByRole('img', { name: 'You are driving' })).toBeNull())
      vi.mocked(api.devControlRelease).mockClear()
      fireEvent(canvas, new Event(use, { bubbles: true }))
      fireEvent.click(screen.getByRole('button', { name: 'Back' }))
      await screen.findByRole('img', { name: 'You are driving' })
      await screen.findByRole('button', { name: 'Reload' })
      expect(api.devControlRelease).not.toHaveBeenCalled()
      expect(screen.getByRole('img', { name: 'You are driving' })).toBeDefined()
    }
    composer.remove()
  })

  it('releases again, on the next status read, a lease whose release failed while focus is elsewhere', async () => {
    const composer = document.body.appendChild(document.createElement('textarea'))
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    await screen.findByRole('img', { name: 'You are driving' })
    vi.mocked(api.devControlRelease).mockRejectedValueOnce(new Error('dev.control.release: connection lost'))
    act(() => composer.focus())
    expect((await screen.findByRole('alert')).textContent).toBe('dev.control.release: connection lost')
    await act(async () => { poll() })
    await waitFor(() => expect(api.devControlRelease).toHaveBeenCalledTimes(2))
    expect(screen.queryByRole('img', { name: 'You are driving' })).toBeNull()
    composer.remove()
  })

  it('offers Release control only while driving', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    expect((await menu('Browser actions')).queryByRole('menuitem', { name: 'Release control' })).toBeNull()
    await userEvent.keyboard('{Escape}')
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    await screen.findByRole('img', { name: 'You are driving' })
    fireEvent.click((await menu('Browser actions')).getByRole('menuitem', { name: 'Release control' }))
    await waitFor(() => expect(api.devControlRelease).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(screen.queryByRole('img', { name: 'You are driving' })).toBeNull())
  })
})

describe('the address bar', () => {
  it('shows the server’s error for a failed navigation and keeps what was typed', async () => {
    vi.mocked(api.devBrowserNavigate).mockRejectedValue(new Error('dev.browser.navigate: browser: page.goto: net::ERR_CONNECTION_REFUSED at http://localhost:9999/'))
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    submit('localhost:9999')
    expect((await screen.findByRole('alert')).textContent).toBe('dev.browser.navigate: browser: page.goto: net::ERR_CONNECTION_REFUSED at http://localhost:9999/')
    expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ direction: 'url', url: 'http://localhost:9999' }))
    expect(address().value).toBe('localhost:9999')
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('keeps what is being typed when the page’s address changes, and shows the new one after', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    expect(address().value).toBe('http://localhost:3000/')
    act(() => address().focus())
    fireEvent.change(address(), { target: { value: 'exam' } })
    vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [{ ...page, url: 'http://localhost:3000/next', page_revision: 4 }], selected_page_id: page.page_id })
    await act(async () => { poll() })
    expect(address().value).toBe('exam')
    fireEvent.keyDown(address(), { key: 'Escape' })
    expect(address().value).toBe('http://localhost:3000/next')
  })

  it('acts on Enter pressed while another navigation is in flight, once it ends', async () => {
    const first = Promise.withResolvers<{ page: DevBrowserPage }>()
    vi.mocked(api.devBrowserNavigate).mockReturnValueOnce(first.promise)
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    submit('slow.test')
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledTimes(1))
    submit('ignored.test')
    submit('next.test')
    expect(api.devBrowserNavigate).toHaveBeenCalledTimes(1)
    await act(async () => { first.resolve({ page: { ...page, url: 'https://slow.test/', page_revision: 4 } }) })
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledTimes(2))
    expect(api.devBrowserNavigate).toHaveBeenLastCalledWith(expect.objectContaining({ url: 'https://next.test', page_revision: 4 }))
  })

  it('keeps a newer address when an earlier one finishes, and when the newer one is refused', async () => {
    const first = Promise.withResolvers<{ page: DevBrowserPage }>()
    vi.mocked(api.devBrowserNavigate)
      .mockReturnValueOnce(first.promise)
      .mockRejectedValueOnce(new Error('dev.browser.navigate: browser: page.goto: net::ERR_NAME_NOT_RESOLVED'))
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    submit('first.test')
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledTimes(1))
    submit('second.test')
    await act(async () => { first.resolve({ page: { ...page, url: 'https://first.test/', page_revision: 4 } }) })
    expect(address().value).toBe('second.test')
    expect(document.activeElement).toBe(address())
    expect((await screen.findByRole('alert')).textContent).toContain('ERR_NAME_NOT_RESOLVED')
    expect(address().value).toBe('second.test')
  })

  it('keeps a refused address when focus left the field while it was loading', async () => {
    const first = Promise.withResolvers<{ page: DevBrowserPage }>()
    vi.mocked(api.devBrowserNavigate).mockReturnValueOnce(first.promise)
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    submit('localhost:9999')
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledTimes(1))
    act(() => screen.getByRole('button', { name: 'Back' }).focus())
    await act(async () => { first.reject(new Error('dev.browser.navigate: browser: page.goto: net::ERR_CONNECTION_REFUSED at http://localhost:9999/')) })
    expect((await screen.findByRole('alert')).textContent).toContain('ERR_CONNECTION_REFUSED')
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 30)) })
    expect(address().value).toBe('localhost:9999')
  })

  it('leaves focus where it went while a navigation was loading', async () => {
    const first = Promise.withResolvers<{ page: DevBrowserPage }>()
    vi.mocked(api.devBrowserNavigate).mockReturnValueOnce(first.promise)
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    submit('slow.test')
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledTimes(1))
    const back = screen.getByRole('button', { name: 'Back' })
    act(() => back.focus())
    const navigated = { ...page, url: 'https://slow.test/', page_revision: 4 }
    vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [navigated], selected_page_id: page.page_id })
    await act(async () => { first.resolve({ page: navigated }) })
    await waitFor(() => expect(address().value).toBe('https://slow.test/'))
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 30)) })
    expect(document.activeElement).toBe(back)
  })

  it('leaves focus where it went in the frame before the page would take it', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    const frames: FrameRequestCallback[] = []
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => frames.push(callback))
    submit('next.test')
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ url: 'https://next.test' })))
    await waitFor(() => expect(document.activeElement).not.toBe(address()))
    const back = screen.getByRole('button', { name: 'Back' })
    act(() => back.focus())
    act(() => { for (const frame of frames.splice(0)) frame(0) })
    expect(document.activeElement).toBe(back)
  })

  it('opens an address handed over by a terminal link', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    act(() => useStore.getState().requestBrowser('run_1', 'http://127.0.0.1:5173/'))
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ direction: 'url', url: 'http://127.0.0.1:5173/' })))
    expect(useStore.getState().browserRequests).toEqual({})
  })

  it('gives the lease back after a terminal link opens while the keyboard stays in the terminal', async () => {
    const terminal = document.body.appendChild(document.createElement('textarea'))
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    act(() => terminal.focus())
    act(() => useStore.getState().requestBrowser('run_1', 'http://127.0.0.1:5173/'))
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ direction: 'url', url: 'http://127.0.0.1:5173/', control_generation: 7 })))
    await waitFor(() => expect(api.devControlRelease).toHaveBeenCalledWith(expect.objectContaining({ control_generation: 7 })))
    expect(screen.queryByRole('img', { name: 'You are driving' })).toBeNull()
    terminal.remove()
  })
})

describe('shortcuts', () => {
  it('puts the keyboard in the address bar when asked from outside', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    act(() => useStore.getState().requestBrowser('run_1', ''))
    expect(document.activeElement).toBe(address())
    expect(useStore.getState().browserRequests).toEqual({})
    expect(api.devBrowserNavigate).not.toHaveBeenCalled()
  })

  it('keeps a key it acted on from the page', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    const canvas = await ready()
    const press = new KeyboardEvent('keydown', { key: 'r', ctrlKey: true, bubbles: true, cancelable: true })
    const forwarded = vi.fn()
    canvas.addEventListener('keydown', forwarded)
    act(() => { canvas.dispatchEvent(press) })
    expect(press.defaultPrevented).toBe(true)
    expect(forwarded).not.toHaveBeenCalled()
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ direction: 'reload' })))
  })

  it('reloads and walks history only with the Browser focused', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    const canvas = await ready()
    fireEvent.keyDown(document.body, { key: 'r', ctrlKey: true })
    expect(api.devControlAcquire).not.toHaveBeenCalled()
    fireEvent.keyDown(canvas, { key: 'r', ctrlKey: true })
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ direction: 'reload' })))
    fireEvent.keyDown(canvas, { key: 'ArrowLeft', altKey: true })
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ direction: 'back' })))
    fireEvent.keyDown(address(), { key: 'ArrowRight', altKey: true })
    await waitFor(() => expect(api.devBrowserNavigate).toHaveBeenCalledWith(expect.objectContaining({ direction: 'forward' })))
  })
})

describe('the viewport', () => {
  beforeEach(() => {
    vi.stubGlobal('ResizeObserver', class {
      constructor(private readonly report: ResizeObserverCallback) {}
      observe(target: Element) {
        this.report([{ target, contentRect: { width: 900.6, height: 600.2 } } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
      }
      unobserve() {}
      disconnect() {}
    })
    vi.spyOn(api, 'devBrowserViewport').mockImplementation(async (params) => ({ page: { ...page, width: params.width, height: params.height, viewport_id: `viewport-${params.width}` } }))
  })

  it('leaves a page nobody drives at its size, then follows the pane once driven', async () => {
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 300)) })
    expect(api.devBrowserViewport).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    await waitFor(() => expect(api.devBrowserViewport).toHaveBeenCalledWith(expect.objectContaining({ width: 900, height: 600, control_generation: 7 })))
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 300)) })
    expect(api.devBrowserViewport).toHaveBeenCalledTimes(1)
  })

  it('applies a preset from the toolbar and keeps it for the run', async () => {
    const view = render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click((await menu('Viewport')).getByRole('menuitemradio', { name: /Phone/ }))
    await waitFor(() => expect(api.devBrowserViewport).toHaveBeenCalledWith(expect.objectContaining({ width: 390, height: 844 })))
    expect(useStore.getState().browserPresets).toEqual({ run_1: 'phone' })
    view.unmount()
  })

  it('waits for a viewport change to finish before starting the next', async () => {
    const first = Promise.withResolvers<{ page: DevBrowserPage }>()
    vi.mocked(api.devBrowserViewport).mockReturnValueOnce(first.promise)
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    await waitFor(() => expect(api.devBrowserViewport).toHaveBeenCalledTimes(1))
    act(() => useStore.getState().setBrowserPreset('run_1', 'phone'))
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 600)) })
    expect(api.devBrowserViewport).toHaveBeenCalledTimes(1)
    await act(async () => { first.resolve({ page: { ...page, page_revision: 4, width: 900, height: 600, viewport_id: 'viewport-900' } }) })
    await waitFor(() => expect(api.devBrowserViewport).toHaveBeenCalledTimes(2))
    expect(api.devBrowserViewport).toHaveBeenLastCalledWith(expect.objectContaining({ width: 390, height: 844, page_revision: 4 }))
  })

  it('opens the first page at the pane’s size', async () => {
    vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: true, running: false, state: 'not_started' })
    vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [] })
    const open = vi.spyOn(api, 'devBrowserOpen').mockRejectedValue(new Error('stop here'))
    render(<BrowserView {...shared} runID="run_1" />)
    await screen.findByRole('heading', { name: 'Open a page' })
    submit('example.com')
    await waitFor(() => expect(open).toHaveBeenCalledWith(expect.objectContaining({ url: 'https://example.com', width: 900, height: 600 })))
  })
})

describe('a narrow panel', () => {
  it('folds by the toolbar’s own width, which the panel’s buttons share', async () => {
    vi.stubGlobal('ResizeObserver', class {
      constructor(private readonly report: ResizeObserverCallback) {}
      observe(target: Element) {
        const width = target.getAttribute('role') === 'toolbar' ? 250 : 900
        this.report([{ target, contentRect: { width, height: 600 } } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
      }
      unobserve() {}
      disconnect() {}
    })
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    for (const name of ['Forward', 'Annotate', 'Screenshot', 'Console and network']) expect(screen.queryByRole('button', { name })).toBeNull()
    expect(screen.getByRole('combobox', { name: 'Address' }).getAttribute('placeholder')).toBe('Address')
    const actions = await menu('Browser actions')
    for (const name of ['Forward', 'Annotate', 'Screenshot', 'Console and network']) expect(actions.getByRole('menuitem', { name })).toBeDefined()
    expect(actions.getByRole('menuitemradio', { name: 'Fit the pane' })).toBeDefined()
  })

  it('keeps the shared page’s size while a notice shows', async () => {
    const measures: Array<() => void> = []
    vi.stubGlobal('ResizeObserver', class {
      constructor(private readonly report: ResizeObserverCallback) {}
      observe(target: Element) {
        // A notice row takes 30px from whatever is under it.
        const measure = () => {
          const notice = document.querySelector('[role=alert]')
          this.report([{ target, contentRect: { width: 900, height: notice && !target.contains(notice) ? 570 : 600 } } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver)
        }
        measures.push(measure)
        measure()
      }
      unobserve() {}
      disconnect() {}
    })
    vi.spyOn(api, 'devBrowserViewport').mockImplementation(async (params) => {
      const fitted = { ...page, width: params.width, height: params.height, viewport_id: `viewport-${params.width}` }
      vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [fitted], selected_page_id: page.page_id })
      return { page: fitted }
    })
    vi.spyOn(api, 'devBrowserScreenshot').mockRejectedValue(new Error('Capture quota reached'))
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
    await waitFor(() => expect(api.devBrowserViewport).toHaveBeenCalledWith(expect.objectContaining({ width: 900, height: 600 })))
    fireEvent.click((await menu('Browser actions')).getByRole('menuitem', { name: 'Screenshot' }))
    expect(await screen.findByText('Capture quota reached')).toBeDefined()
    act(() => { for (const measure of measures) measure() })
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 600)) })
    expect(vi.mocked(api.devBrowserViewport).mock.calls.map(([params]) => params.height)).toEqual([600])
  })
})

describe('pages', () => {
  const popup: DevBrowserPage = { ...page, page_id: 'page-2', title: 'Authentication popup', url: 'http://localhost:3000/popup' }

  it('shows no strip for one page, then marks a page that opened by itself', async () => {
    const action = vi.spyOn(api, 'devBrowserAction').mockResolvedValue({ page: popup })
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    expect(screen.queryByRole('tablist', { name: 'Pages' })).toBeNull()
    vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [page, popup], selected_page_id: page.page_id })
    await act(async () => { poll() })
    const strip = within(screen.getByRole('tablist', { name: 'Pages' }))
    expect(strip.getByRole('tab', { name: 'App' }).getAttribute('aria-selected')).toBe('true')
    fireEvent.click(strip.getByRole('tab', { name: 'Authentication popup (new)' }))
    await waitFor(() => expect(action).toHaveBeenCalledWith(expect.objectContaining({ action: 'select', page_id: 'page-2', control_generation: 7 })))
  })

  it('opens a blank page and puts the caret in the address bar', async () => {
    const blank = { ...page, page_id: 'page-3', url: 'about:blank', title: '' }
    const open = vi.spyOn(api, 'devBrowserOpen').mockImplementation(async (target) => {
      vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [page, blank], selected_page_id: blank.page_id })
      return { page: blank, control: { control_session_id: target.control_session_id, control_generation: target.control_generation } }
    })
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click((await menu('Browser actions')).getByRole('menuitem', { name: 'New page' }))
    await waitFor(() => expect(open).toHaveBeenCalledWith(expect.objectContaining({ session_id: page.session_id, url: '', control_generation: 7 })))
    await waitFor(() => expect(document.activeElement).toBe(address()))
    expect(address().value).toBe('')
  })

  it('gives the lease back and leaves the keyboard where it went when a new page opens after focus moved elsewhere', async () => {
    const composer = document.body.appendChild(document.createElement('textarea'))
    const blank = { ...page, page_id: 'page-3', url: 'about:blank', title: '' }
    const opening = Promise.withResolvers<{ page: DevBrowserPage; control: { control_session_id: string; control_generation: number } }>()
    const open = vi.spyOn(api, 'devBrowserOpen').mockReturnValue(opening.promise)
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click((await menu('Browser actions')).getByRole('menuitem', { name: 'New page' }))
    await waitFor(() => expect(open).toHaveBeenCalledTimes(1))
    const session = open.mock.calls[0][0].control_session_id
    act(() => composer.focus())
    expect(api.devControlRelease).not.toHaveBeenCalled()
    vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [page, blank], selected_page_id: blank.page_id })
    await act(async () => { opening.resolve({ page: blank, control: { control_session_id: session, control_generation: 8 } }) })
    await waitFor(() => expect(api.devControlRelease).toHaveBeenCalledWith({ run_id: 'run_1', surface, control_session_id: session, control_generation: 8 }))
    expect(api.devControlRelease).toHaveBeenCalledTimes(1)
    await screen.findByRole('tablist', { name: 'Pages' })
    expect(document.activeElement).toBe(composer)
    expect(screen.queryByRole('img', { name: 'You are driving' })).toBeNull()
    composer.remove()
  })
})

describe('closing and resetting', () => {
  async function openConfirmation(action: 'Close page…' | 'Reset browser…') {
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    fireEvent.click((await menu('Browser actions')).getByRole('menuitem', { name: action }))
    return screen.findByRole('alertdialog')
  }

  it.each(['Close page…', 'Reset browser…'] as const)('cancels %s without mutating and returns focus to the menu button', async (action) => {
    const close = vi.spyOn(api, 'devBrowserClose')
    const reset = vi.spyOn(api, 'devBrowserReset')
    const dialog = await openConfirmation(action)
    const cancel = within(dialog).getByRole('button', { name: 'Cancel' })
    await waitFor(() => expect(document.activeElement).toBe(cancel))
    fireEvent.click(cancel)
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Browser actions' })))
    expect(close).not.toHaveBeenCalled()
    expect(reset).not.toHaveBeenCalled()
  })

  it('gives the keyboard back to a page’s close button on a cancel, and to Browser actions once the page closed', async () => {
    const docs = { ...page, page_id: 'page-2', title: 'Docs' }
    vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [page, docs], selected_page_id: page.page_id })
    const listed = Promise.withResolvers<Awaited<ReturnType<typeof api.devBrowserPages>>>()
    const close = vi.spyOn(api, 'devBrowserClose').mockImplementation(async () => {
      vi.mocked(api.devBrowserPages).mockReturnValue(listed.promise)
      return { closed: true }
    })
    render(<BrowserView {...shared} runID="run_1" />)
    const closeApp = await screen.findByRole('button', { name: 'Close App' })
    fireEvent.click(closeApp)
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(document.activeElement).toBe(closeApp))
    fireEvent.click(closeApp)
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Close page' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(close).toHaveBeenCalledTimes(1)
    await act(async () => { listed.resolve({ pages: [docs], selected_page_id: docs.page_id }) })
    await waitFor(() => expect(screen.queryByRole('tablist', { name: 'Pages' })).toBeNull())
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Browser actions' }))
  })

  it.each(['session', 'generation', 'page', 'revision', 'blur'] as const)('refuses a close after its captured %s changes', async (changed) => {
    const close = vi.spyOn(api, 'devBrowserClose')
    const dialog = await openConfirmation('Close page…')
    if (changed === 'session') {
      vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: true, running: true, state: 'running', session_id: 'replacement-browser' })
    } else if (changed === 'generation') {
      controller = { ...controller!, control_generation: controller!.control_generation + 1 }
    } else if (changed === 'page') {
      vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [page, { ...page, page_id: 'replacement-page' }], selected_page_id: 'replacement-page' })
    } else if (changed === 'revision') {
      vi.mocked(api.devBrowserPages).mockResolvedValue({ pages: [{ ...page, page_revision: page.page_revision + 1 }], selected_page_id: page.page_id })
    } else fireEvent.blur(window)
    await act(async () => { poll() })
    const confirm = within(dialog).getByRole('button', { name: 'Close page' })
    expect(confirm.hasAttribute('disabled')).toBe(true)
    fireEvent.click(confirm)
    expect(close).not.toHaveBeenCalled()
    expect(within(dialog).getByRole('alert').textContent).toContain('control changed')
  })

  it('never resets a replacement session after confirmation was opened', async () => {
    const reset = vi.spyOn(api, 'devBrowserReset')
    const dialog = await openConfirmation('Reset browser…')
    vi.mocked(api.devBrowserStatus).mockResolvedValue({ available: true, running: true, state: 'running', session_id: 'replacement-browser' })
    await act(async () => { poll() })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Reset browser' }))
    expect(reset).not.toHaveBeenCalled()
  })

  it('opens the next page in the session a reset returned, before the next status read', async () => {
    vi.spyOn(api, 'devBrowserReset').mockImplementation(async () => {
      controller = null
      vi.mocked(api.devBrowserStatus).mockReturnValue(new Promise(() => {}))
      return { session_id: 'browser-2' }
    })
    const open = vi.spyOn(api, 'devBrowserOpen').mockRejectedValue(new Error('stop here'))
    const dialog = await openConfirmation('Reset browser…')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Reset browser' }))
    expect(await screen.findByRole('heading', { name: 'Open a page' })).toBeDefined()
    submit('localhost:3000')
    await waitFor(() => expect(open).toHaveBeenCalledWith(expect.objectContaining({ session_id: 'browser-2', url: 'http://localhost:3000' })))
    expect(api.devControlAcquire).toHaveBeenLastCalledWith(expect.objectContaining({ surface: { ...surface, incarnation: 'browser-2' } }))
  })

  it('submits the captured close once and keeps a raw refusal in the confirmation', async () => {
    const { promise, reject } = Promise.withResolvers<DevBrowserCloseResult>()
    const close = vi.spyOn(api, 'devBrowserClose').mockReturnValue(promise)
    const dialog = await openConfirmation('Close page…')
    const confirm = within(dialog).getByRole('button', { name: 'Close page' })
    fireEvent.click(confirm)
    fireEvent.click(confirm)
    await waitFor(() => expect(close).toHaveBeenCalled())
    expect(close).toHaveBeenCalledTimes(1)
    expect(close).toHaveBeenCalledWith({
      run_id: 'run_1', session_id: page.session_id, page_id: page.page_id, page_revision: page.page_revision,
      control_session_id: controller!.control_session_id, control_generation: controller!.control_generation,
    })
    expect(within(dialog).getByRole('button', { name: 'Cancel' }).hasAttribute('disabled')).toBe(true)
    await act(async () => { reject(new Error('The shared page is protected by server policy')) })
    expect(within(dialog).getByRole('alert').textContent).toBe('The shared page is protected by server policy')
    expect(within(dialog).getByRole('button', { name: 'Cancel' }).hasAttribute('disabled')).toBe(false)
  })

  it('lets a watcher capture evidence but not close or reset what someone else drives', async () => {
    controller = peer
    const screenshot = vi.spyOn(api, 'devBrowserScreenshot').mockRejectedValue(new Error('Capture quota reached'))
    const close = vi.spyOn(api, 'devBrowserClose')
    const reset = vi.spyOn(api, 'devBrowserReset')
    render(<BrowserView {...shared} runID="run_1" />)
    await ready()
    for (const name of ['Close page…', 'Reset browser…']) {
      fireEvent.click((await menu('Browser actions')).getByRole('menuitem', { name }))
      expect(await screen.findByText('Pat is driving. Take control to use the page.')).toBeDefined()
      expect(screen.queryByRole('alertdialog')).toBeNull()
    }
    fireEvent.click((await menu('Browser actions')).getByRole('menuitem', { name: 'Screenshot' }))
    await waitFor(() => expect(screenshot).toHaveBeenCalledWith({ run_id: 'run_1', session_id: page.session_id, page_id: page.page_id, page_revision: page.page_revision }))
    await waitFor(() => expect(screen.getByRole('alert').textContent).toBe('Capture quota reached'))
    expect(close).not.toHaveBeenCalled()
    expect(reset).not.toHaveBeenCalled()
    expect(api.devControlAcquire).not.toHaveBeenCalled()
  })
})
