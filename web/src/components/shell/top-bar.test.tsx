import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { onTestFinished } from 'vitest'
import { AppShell } from '@/components/shell/app-shell'
import { TopBar } from '@/components/shell/top-bar'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { hydrate } from '@/store/sync'
import { fakeApi, otherWorkspace, run, serverInfo, vera, workspace } from '@/test/fixtures'

Element.prototype.scrollIntoView = vi.fn()

const asking = [
  run({ id: 'run_2', task: 'answer the schema question', status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which schema?' }),
  run({ id: 'run_3', task: 'ship the invoice export', status: 'needs-attention', state: 'failed', outcome_unseen: true, workspace_id: otherWorkspace.id }),
]

async function shell(runs = asking) {
  useStore.setState({ sidebarCollapsed: false, activeWorkspace: '', ownerFilter: '', route: { name: 'board', params: {} } })
  useStore.getState().setOnboarded(true)
  await hydrate(useStore, fakeApi({ workspaceListFull: vi.fn(async () => [workspace, otherWorkspace]) }))
  useStore.setState({
    activeWorkspace: workspace.id,
    runs: Object.fromEntries([run(), ...runs].map((r) => [r.id, toRecord(r)])),
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events'], local: [] },
  })
}

// jsdom counts a header inside main as a banner; a browser does not.
const topBar = () => within(screen.getAllByRole('banner').find((header) => !header.closest('main'))!)
const tabs = () => within(topBar().getByRole('navigation', { name: 'Main navigation' }))

describe('top bar', () => {
  beforeEach(() => {
    useStore.setState({
      info: serverInfo,
      capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach', 'terminal'] },
      route: { name: 'board', params: {} },
    })
  })

  it('lists every page as a tab in order, Home first, with no menu for the ones that do not fit', () => {
    render(<TopBar />)
    expect(tabs().getAllByRole('button').map((tab) => tab.textContent)).toEqual(
      ['Home', 'Needs you', 'Review', 'Agents', 'Environment', 'Files', 'Memory', 'Templates', 'Insights', 'Activity'],
    )
    expect(screen.queryByRole('button', { name: 'More navigation' })).toBeNull()
  })

  it('keeps the current page tab in view as the strip changes size', () => {
    const resized = new Set<ResizeObserverCallback>()
    vi.stubGlobal('ResizeObserver', class {
      constructor(readonly callback: ResizeObserverCallback) { resized.add(callback) }
      observe() {}
      disconnect() { resized.delete(this.callback) }
    })
    onTestFinished(() => { vi.unstubAllGlobals() })
    render(<TopBar />)
    act(() => useStore.setState({ route: { name: 'timeline', params: {} } }))
    const scroll = vi.mocked(Element.prototype.scrollIntoView)
    scroll.mockClear()

    act(() => resized.forEach((callback) => callback([], {} as ResizeObserver)))

    expect(scroll.mock.contexts).toEqual([tabs().getByRole('button', { name: 'Activity' }).closest('li')])
  })

  it('ends with the mark and the release, its whole version on hover', () => {
    render(<TopBar />)
    expect(topBar().getAllByRole('img', { name: 'Cloudfield' }).map((mark) => mark.getAttribute('src'))).toEqual(['/cloudfield-mark.svg', '/cloudfield-mark-for-light-backgrounds.svg'])
    expect(topBar().getByText('v1.2.3').getAttribute('title')).toBe(serverInfo.server_version)
  })

  it('lights a page tab under the pointer with the frame hover and leaves the current one to its gliding fill', () => {
    render(<TopBar />)
    const home = tabs().getByRole('button', { name: 'Home' })
    const agents = tabs().getByRole('button', { name: 'Agents' })
    expect(home.getAttribute('aria-current')).toBe('page')
    expect(home.className).toContain('hover:not-aria-disabled:bg-transparent')
    expect(agents.className).toContain('hover:not-aria-disabled:bg-hover-chrome')
    expect(agents.className).not.toMatch(/:bg-hover(?!-chrome)/)
    expect(topBar().getByRole('navigation').parentElement!.querySelector('[data-slot=sliding-indicator]')!.className).toContain('bg-selection')
  })
})

describe('Needs you tab', () => {
  it('carries the count the sidebar\'s Needs you group shows, and opens Needs you', async () => {
    await shell()
    render(<AppShell />)
    const tab = tabs().getByRole('button', { name: 'Needs you, 2 waiting' })
    expect(tab.textContent).toBe('Needs you2')
    expect(tab.getAttribute('aria-current')).toBeNull()

    fireEvent.click(tab)
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: {} })
    expect(tab.getAttribute('aria-current')).toBe('page')

    useStore.getState().navigate('needs-you', { tab: 'history' })
    fireEvent.click(tab)
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { tab: 'history' } })
  })

  it('shows no count when nothing waits', async () => {
    await shell([])
    render(<AppShell />)
    expect(tabs().getByRole('button', { name: 'Needs you' }).textContent).toBe('Needs you')
  })

  it('shows for a member who cannot launch, and not on a gateway without attention.list', async () => {
    await shell()
    useStore.setState({ info: { ...serverInfo, member: vera } })
    const { unmount } = render(<AppShell />)
    expect(screen.queryByRole('button', { name: /New session/ })).toBeNull()
    // Nothing of Alice's waits on Vera.
    expect(tabs().getByRole('button', { name: 'Needs you' })).toBeDefined()
    unmount()

    useStore.setState({ capabilities: { gateway: 'local', methods: ['run.list', 'run.launch'], ws: ['events'], local: [] } })
    render(<AppShell />)
    // Home's own Needs you column folds from a button of that name; the shell's button is outside the page.
    expect(screen.queryAllByRole('button', { name: /^Needs you(, \d+ waiting)?$/ }).filter((button) => !button.closest('main'))).toEqual([])
  })
})

describe('Review tab', () => {
  it('counts the finished sessions waiting for a decision in every workspace, in the done colour, and opens Review', async () => {
    await shell([
      run({ id: 'run_4', task: 'add retry to the export', status: 'needs-attention', state: 'finished', review: 'ready' }),
      run({ id: 'run_5', task: 'rename the webhooks', status: 'needs-attention', state: 'finished', review: 'later', workspace_id: otherWorkspace.id }),
    ])
    render(<AppShell />)
    const tab = tabs().getByRole('button', { name: 'Review, 2 to review' })
    expect(tab.querySelector('[data-slot="count-badge"]')!.className).toContain('text-state-done')
    fireEvent.click(tab)
    expect(useStore.getState().route.name).toBe('review')
  })

  it('shows no count when nothing waits for a decision', async () => {
    await shell([])
    render(<AppShell />)
    expect(tabs().getByRole('button', { name: 'Review' }).textContent).toBe('Review')
  })
})

describe('with the sidebar hidden', () => {
  it('holds New session, the Assistant and your account, whose menu reaches Members and Settings', async () => {
    await shell()
    useStore.setState({ sidebarCollapsed: true })
    render(<AppShell />)
    expect(screen.queryByRole('navigation', { name: 'Cloudfield' })).toBeNull()
    expect(topBar().getByRole('group', { name: 'New session' })).toBeDefined()

    fireEvent.keyDown(topBar().getByRole('button', { name: 'Alice, Connecting' }), { key: 'Enter' })
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Members' }))
    expect(useStore.getState().route.name).toBe('members')
  })
})
